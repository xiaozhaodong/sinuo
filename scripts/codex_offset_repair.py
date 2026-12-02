#!/usr/bin/env python3
"""Codex 历史偏移纠偏。

背景
  Codex 按“解压后的字节偏移”记录 rollout 日志中的位置，共有两处：
    1. thread_history_1.sqlite：每个回合的起止位置和下次读取位置；
    2. 分段日志首行 session_meta.payload.history_base.end_byte_offset：上一段日志在哪个字节结束。
  外部工具改写日志首行后（codex-threadripper 预留 256 字节空白、provider 名变长等），
  改写之前记下的偏移会整体比真实位置早 k 字节。

修改范围
  数据库只改三列偏移；日志只等长改写分段首行里的那个数字，其余字节不变，
  保留文件权限和修改时间。不改 state_5.sqlite。

日志定位
  新版 Codex 一个会话可以有多个分段日志：rollout-<时间>-<会话ID>_<分段ID>.jsonl[.zst]，
  历史索引按分段 ID 记录；旧版只有 rollout-<时间>-<会话ID>.jsonl[.zst]，按会话 ID 记录。
  因此按文件名里最后一个 ID 找日志；state_5.threads.rollout_path 只指向会话最新的分段，仅作备用。

判定规则
  ordinal 是会话内的全局序号：记录行带 "ordinal" 字段时以它为准，没有时取上一行 +1（首行为 0）。
  偏移应等于对应 ordinal 那一行的起点，最后一行之后的 ordinal 对应文件末尾：
    thread_turns.rollout_byte_offset                          -> rollout_ordinal
    thread_turns.rollout_end_byte_offset                      -> rollout_end_ordinal + 1
    thread_history_projection_state.next_rollout_byte_offset  -> next_rollout_ordinal
    history_base.end_byte_offset（在上一段日志里）            -> history_base.end_ordinal_exclusive

  数据库偏移只有同时满足下面几条的线程才修，其余只报告不动：
    1. 所有错位都是同一个正数 k，且 k 不超过首行长度；
    2. 错位偏移都不晚于已对齐偏移（旧偏移在前、首行改写后新记的在后）；
    3. 修正后的位置都是一条 JSON 记录的行首，且该行的 ordinal 与索引一致。
  history_base 只在错位为正、不超过上一段首行长度、且能等长改写时才修。

用法
  python3 codex_offset_repair.py                    只读预览（默认）
  python3 codex_offset_repair.py --apply            备份后写入，写后复核
  python3 codex_offset_repair.py --restore UNDO     按撤销文件还原
  --codex-home DIR   指定 Codex 目录（默认 $CODEX_HOME 或 ~/.codex），可指向私有副本做演练
"""
from __future__ import annotations

import argparse
import collections
import contextlib
import datetime as dt
import hashlib
import json
import os
import pathlib
import re
import shutil
import sqlite3
import stat
import subprocess
import sys
import tempfile
from typing import Any, NamedTuple, NoReturn, Optional

try:
    import zstandard
except ImportError:  # 只有遇到 .zst 日志时才需要
    zstandard = None

HIST_DB = "thread_history_1.sqlite"
STATE_DB = "state_5.sqlite"
ROLLOUT_DIRS = ("sessions", "archived_sessions")
ZSTD_MAGIC = b"\x28\xb5\x2f\xfd"
HEAD_LIMIT = 64 << 20

_UUID = r"[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}"
ROLLOUT_NAME = re.compile(rf"^rollout-.*?-({_UUID})(?:_({_UUID}))?\.jsonl(?:\.zst)?$")
# 只认行首对象的顶层 ordinal（紧跟在 timestamp 之后或作为第一个键），不会误认 payload 里的同名字段。
ORDINAL_RE = re.compile(rb'\{(?:"timestamp":"[^"\\]{0,64}",)?"ordinal":(\d+)[,}]')
HISTORY_BASE_RE = re.compile(rb'"history_base"\s*:\s*\{')
END_OFFSET_RE = re.compile(rb'"end_byte_offset"\s*:\s*(\d+)')

# kind -> (表, 偏移列, 是否按 turn_id 定位)
COLUMNS = {
    "next": ("thread_history_projection_state", "next_rollout_byte_offset", False),
    "start": ("thread_turns", "rollout_byte_offset", True),
    "end": ("thread_turns", "rollout_end_byte_offset", True),
}
REQUIRED_SCHEMA = {
    HIST_DB: {
        "thread_history_projection_state": {
            "thread_id", "next_rollout_byte_offset", "next_rollout_ordinal"},
        "thread_turns": {
            "thread_id", "turn_id", "rollout_ordinal", "rollout_byte_offset",
            "rollout_end_ordinal", "rollout_end_byte_offset"},
    },
    STATE_DB: {"threads": {"id", "rollout_path"}},
}

PROCESS_PATTERNS = [re.compile(p) for p in (
    r"Codex Framework\.framework",
    r"/Codex\.app/",
    r"\bCodex \(",
    r"(^|/)codex(\s|$)",
    r"\bcodex[\w.-]* app-server\b",
    r"codex-threadripper",
)]
PROCESS_IGNORE = ("codex-cleaner", "codex_offset_repair")


class Ref(NamedTuple):
    kind: str
    thread: str
    turn: Optional[str]
    offset: Optional[int]
    ordinal: Optional[int]  # 偏移应指向的记录序号


def die(msg: str, code: int = 1) -> NoReturn:
    print(f"错误：{msg}", file=sys.stderr)
    sys.exit(code)


def connect(home: pathlib.Path, name: str, write: bool = False) -> sqlite3.Connection:
    path = home / name
    if not path.is_file():
        die(f"找不到 {path}")
    if write:
        return sqlite3.connect(str(path), timeout=5, isolation_level=None)
    return sqlite3.connect(path.resolve().as_uri() + "?mode=ro", uri=True, timeout=5)


def check_schema(home: pathlib.Path):
    for db, tables in REQUIRED_SCHEMA.items():
        conn = connect(home, db)
        try:
            for table, cols in tables.items():
                have = {r[1] for r in conn.execute(f"PRAGMA table_info({table})")}
                missing = cols - have
                if missing:
                    die(f"{db}.{table} 缺少列 {sorted(missing)}，不支持这个 Codex 版本，未做任何修改")
        finally:
            conn.close()


def running_codex() -> Optional[list[str]]:
    try:
        out = subprocess.run(["ps", "-axo", "pid=,args="], capture_output=True,
                             text=True, check=True).stdout
    except (OSError, subprocess.CalledProcessError):
        return None
    hits = []
    for line in out.splitlines():
        pid, _, cmd = line.strip().partition(" ")
        if not pid.isdigit() or int(pid) == os.getpid():
            continue
        if any(s in cmd for s in PROCESS_IGNORE):
            continue
        if any(p.search(cmd) for p in PROCESS_PATTERNS):
            hits.append(f"{pid} {cmd[:160]}")
    return hits


def require_codex_stopped(args):
    if args.skip_process_check:
        print("警告：已跳过 Codex 进程检查", file=sys.stderr)
        return
    hits = running_codex()
    if hits is None:
        die("无法列出进程；确认 Codex 已退出后加 --skip-process-check 重试")
    if hits:
        die("Codex 仍在运行，请先完全退出：\n  " + "\n  ".join(hits[:10]))


# ---------------------------------------------------------------- 日志文件

def parse_rollout_name(name: str) -> Optional[tuple[str, Optional[str]]]:
    """返回 (会话 ID, 分段 ID)；不是 rollout 文件名时返回 None。"""
    m = ROLLOUT_NAME.match(name)
    if not m:
        return None
    return m.group(1).lower(), (m.group(2).lower() if m.group(2) else None)


def rollout_key(name: str) -> Optional[str]:
    parsed = parse_rollout_name(name)
    if parsed is None:
        return None
    session, segment = parsed
    return segment or session


def rollout_index(home: pathlib.Path) -> dict[str, list[str]]:
    """文件名最后一个 ID -> 日志路径。"""
    index: dict[str, list[str]] = collections.defaultdict(list)
    for sub in ROLLOUT_DIRS:
        for root, _, files in os.walk(home / sub):
            for name in files:
                key = rollout_key(name)
                if key:
                    index[key].append(os.path.join(root, name))
    return index


def rebase_state_path(home: pathlib.Path, state_path: str) -> Optional[str]:
    """把 state_5 记录的路径映射到当前 codex-home 下；映射不进来的返回 None。

    state_5 存的是写入时的绝对路径。Codex 目录被复制或挪动后（样本、其他机器），
    原路径可能指向别处的同名文件，绝不能读 codex-home 之外的日志。
    """
    p = pathlib.PurePath(os.path.expanduser(state_path))
    if not p.is_absolute():
        return str(home / p)
    parts = p.parts
    for i in range(len(parts) - 1, -1, -1):
        if parts[i] in ROLLOUT_DIRS:
            return str(home.joinpath(*parts[i:]))
    try:
        pathlib.Path(os.path.realpath(p)).relative_to(home)
    except ValueError:
        return None
    return str(p)


def find_rollouts(home: pathlib.Path, tid: str, index: dict[str, list[str]],
                  state_path: Optional[str]) -> list[str]:
    key = tid.lower()
    found = sorted({os.path.realpath(p) for p in index.get(key, [])})
    if found or not state_path:
        return found
    # 备用：默认目录里没有时才看 state_5 的记录，文件名也必须以这个 ID 结尾。
    p = rebase_state_path(home, state_path)
    if p is None:
        return []
    base = p[:-4] if p.endswith(".zst") else p
    return sorted({os.path.realpath(c) for c in (base, base + ".zst")
                   if os.path.isfile(c) and rollout_key(os.path.basename(c)) == key})


def _zstd():
    zstd = zstandard
    if zstd is None:
        die("读取 .zst 日志需要 zstandard：python3 -m pip install zstandard")
    return zstd


def _stream(dctx, src):
    try:
        return dctx.stream_reader(src, read_across_frames=True)
    except TypeError:
        return dctx.stream_reader(src)


def decompress(raw: bytes) -> bytes:
    reader = _stream(_zstd().ZstdDecompressor(), raw)
    chunks = []
    while True:
        chunk = reader.read(1 << 20)
        if not chunk:
            break
        chunks.append(chunk)
    return b"".join(chunks)


def compress(data: bytes) -> bytes:
    payload = _zstd().ZstdCompressor(level=3, write_checksum=True).compress(data)
    if decompress(payload) != data:
        raise RuntimeError("重新压缩后解压结果不一致")
    return payload


def read_rollout(path: str) -> bytes:
    with open(path, "rb") as f:
        raw = f.read()
    return decompress(raw) if raw[:4] == ZSTD_MAGIC else raw


def read_head(path: str) -> bytes:
    """只读首行（含换行）；压缩日志流式解压到第一个换行为止。"""
    with open(path, "rb") as f:
        magic = f.read(4)
        f.seek(0)
        reader = _stream(_zstd().ZstdDecompressor(), f) if magic == ZSTD_MAGIC else f
        buf = bytearray()
        while len(buf) < HEAD_LIMIT:
            chunk = reader.read(1 << 16)
            if not chunk:
                break
            i = chunk.find(b"\n")
            if i >= 0:
                buf += chunk[:i + 1]
                break
            buf += chunk
        return bytes(buf)


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def sha256_file(path: str) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def replace_file(path: str, payload: bytes, like: os.stat_result):
    """同目录临时文件 + 原子替换，沿用 like 的权限和访问/修改时间。"""
    d = os.path.dirname(path)
    fd, tmp = tempfile.mkstemp(prefix=".codex_offset_repair-", dir=d)
    try:
        with os.fdopen(fd, "wb") as f:
            f.write(payload)
            f.flush()
            os.fsync(f.fileno())
        os.chmod(tmp, stat.S_IMODE(like.st_mode))
        os.utime(tmp, ns=(like.st_atime_ns, like.st_mtime_ns))
        os.replace(tmp, path)
    except BaseException:
        with contextlib.suppress(FileNotFoundError):
            os.unlink(tmp)
        raise
    dfd = os.open(d, os.O_RDONLY)
    try:
        os.fsync(dfd)
    finally:
        os.close(dfd)


def line_starts(data: bytes) -> list[int]:
    """每行起点；日志以换行结尾时，最后一项是 EOF（下一条记录将写入的位置）。"""
    starts = [0]
    i = data.find(b"\n")
    while i >= 0:
        starts.append(i + 1)
        i = data.find(b"\n", i + 1)
    return starts


def ordinal_positions(data: bytes, starts: list[int]) -> tuple[Optional[dict[int, int]], int]:
    """ordinal -> 行起点；ordinal 不递增时返回 None。第二项是带显式 ordinal 的行数。"""
    lines = len(starts) - 1  # 调用方已保证日志以换行结尾
    pos: dict[int, int] = {}
    explicit, prev = 0, None
    for i in range(lines):
        m = ORDINAL_RE.match(data, starts[i])
        if m:
            ordinal = int(m.group(1))
            explicit += 1
        else:
            ordinal = 0 if prev is None else prev + 1
        if prev is not None and ordinal <= prev:
            return None, explicit
        pos[ordinal] = starts[i]
        prev = ordinal
    pos[0 if prev is None else prev + 1] = starts[lines]
    return pos, explicit


def skip(reason: str, **extra) -> dict:
    return {"status": "skip", "reason": reason, **extra}


# ---------------------------------------------------------------- 数据库偏移

def load_refs(hist: sqlite3.Connection, only: Optional[set]) -> dict[str, list[Ref]]:
    refs: dict[str, list[Ref]] = collections.defaultdict(list)
    for tid, off, ordn in hist.execute(
            "SELECT thread_id, next_rollout_byte_offset, next_rollout_ordinal "
            "FROM thread_history_projection_state"):
        if only is None or tid in only:
            refs[tid].append(Ref("next", tid, None, off, ordn))
    for tid, turn, so, sord, eo, eord in hist.execute(
            "SELECT thread_id, turn_id, rollout_byte_offset, rollout_ordinal, "
            "rollout_end_byte_offset, rollout_end_ordinal FROM thread_turns"):
        if only is not None and tid not in only:
            continue
        if so is not None:
            refs[tid].append(Ref("start", tid, turn, so, sord))
        if eo is not None:
            refs[tid].append(Ref("end", tid, turn, eo, None if eord is None else eord + 1))
    return refs


def analyze(refs: list[Ref], data: bytes) -> dict:
    if data and not data.endswith(b"\n"):
        return skip("日志末行不完整")
    starts = line_starts(data)
    pos, explicit = ordinal_positions(data, starts)
    lines = len(starts) - 1
    info = {"ordinal_mode": "implicit" if explicit == 0 else
            ("explicit" if explicit == lines else "partial")}
    if pos is None:
        return skip("日志里的 ordinal 不递增", **info)

    head_len = starts[1] if len(starts) > 1 else 0
    checked = []
    for r in refs:
        if r.offset is None or r.ordinal is None:
            return skip("索引缺少 ordinal", **info)
        expected = pos.get(r.ordinal)
        if expected is None:
            return skip("索引的 ordinal 在日志里找不到", **info)
        checked.append((r, expected, expected - r.offset))

    drifted = [c for c in checked if c[2] != 0]
    if not drifted:
        return {"status": "aligned", **info}
    shifts = sorted({c[2] for c in drifted})
    if len(shifts) != 1:
        return skip("错位量不一致", shifts=shifts[:10], **info)
    k = shifts[0]
    if k < 0:
        return skip("偏移比行首靠后", shifts=shifts, **info)
    if k > head_len:
        return skip("错位量超过首行长度", shifts=shifts, **info)
    if any(expected == 0 for _, expected, _ in drifted):
        return skip("首行偏移出现错位", **info)
    aligned = [expected for _, expected, s in checked if s == 0 and expected > 0]
    if aligned and max(expected for _, expected, _ in drifted) > min(aligned):
        return skip("错位偏移出现在已对齐偏移之后", **info)
    for _, expected, _ in drifted:
        if expected < len(data) and data[expected:expected + 1] != b"{":
            return skip("修正后的位置不是记录行首", **info)

    head = data[:head_len].rstrip(b"\r\n")
    return {
        "status": "repair",
        "shift": k,
        "head_trailing_spaces": len(head) - len(head.rstrip(b" ")),
        "fixes": [{"kind": r.kind, "turn": r.turn, "old": r.offset, "new": expected}
                  for r, expected, _ in drifted],
        **info,
    }


def scan(home: pathlib.Path, only: Optional[set] = None, progress: bool = True,
         index: Optional[dict[str, list[str]]] = None) -> list[dict]:
    state, hist = connect(home, STATE_DB), connect(home, HIST_DB)
    try:
        paths = dict(state.execute("SELECT id, rollout_path FROM threads"))
        refs = load_refs(hist, only)
    finally:
        state.close()
        hist.close()
    if index is None:
        index = rollout_index(home)

    results = []
    for i, tid in enumerate(sorted(refs), 1):
        if progress and i % 200 == 0:
            print(f"... 已扫描 {i}/{len(refs)}", file=sys.stderr)
        base = {"thread": tid, "in_state": tid in paths}
        files = find_rollouts(home, tid, index, paths.get(tid))
        if not files:
            results.append({**base, "status": "orphan", "reason": "找不到以该 ID 结尾的日志文件"})
            continue
        if len(files) > 1:
            results.append({**base, **skip("多个日志文件对应同一 ID"), "paths": files})
            continue
        path = files[0]
        parsed = parse_rollout_name(os.path.basename(path))
        base.update(path=path, session=parsed[0] if parsed else None,
                    segment=bool(parsed and parsed[1]))
        st = os.stat(path)
        try:
            data = read_rollout(path)
        except Exception as e:  # 损坏的压缩文件等，只跳过这个线程
            results.append({**base, **skip(f"读取日志失败: {e}")})
            continue
        results.append({**base, "size": st.st_size, "mtime_ns": st.st_mtime_ns,
                        **analyze(refs[tid], data)})
    return results


# ---------------------------------------------------------------- 分段首行里的 history_base

def json_object_end(data: bytes, start: int) -> Optional[int]:
    """data[start] 是 '{'，返回与之匹配的 '}' 之后的位置。"""
    depth, in_str, esc = 0, False, False
    for i in range(start, len(data)):
        c = data[i]
        if in_str:
            if esc:
                esc = False
            elif c == 0x5C:
                esc = True
            elif c == 0x22:
                in_str = False
            continue
        if c == 0x22:
            in_str = True
        elif c == 0x7B:
            depth += 1
        elif c == 0x7D:
            depth -= 1
            if depth == 0:
                return i + 1
    return None


def history_base_span(head: bytes) -> Optional[tuple[int, int]]:
    """首行里 history_base.end_byte_offset 数字的字节区间；找不到或不唯一时返回 None。"""
    objs = list(HISTORY_BASE_RE.finditer(head))
    if len(objs) != 1:
        return None
    start = objs[0].end() - 1
    end = json_object_end(head, start)
    if end is None:
        return None
    nums = list(END_OFFSET_RE.finditer(head, start, end))
    if len(nums) != 1:
        return None
    return nums[0].span(1)


def history_base_of(obj) -> Optional[dict]:
    if not isinstance(obj, dict) or obj.get("type") != "session_meta":
        return None
    payload = obj.get("payload")
    hb = payload.get("history_base") if isinstance(payload, dict) else None
    return hb if isinstance(hb, dict) else None


def history_base_patch(head: bytes, new: int) -> tuple[Optional[bytes], str]:
    """等长改写首行里的 end_byte_offset；返回 (新首行, 失败原因)。"""
    try:
        obj = json.loads(head)
    except ValueError:
        return None, "首行不是合法 JSON"
    hb = history_base_of(obj)
    if hb is None or not isinstance(hb.get("end_byte_offset"), int):
        return None, "首行没有 history_base.end_byte_offset"
    span = history_base_span(head)
    if span is None or int(head[span[0]:span[1]]) != hb["end_byte_offset"]:
        return None, "首行里定位不到 end_byte_offset"

    eol_len = 2 if head.endswith(b"\r\n") else 1 if head.endswith(b"\n") else 0
    body, eol = head[:len(head) - eol_len], head[len(head) - eol_len:]
    s, e = span
    digits = str(new).encode()
    out = body[:s] + digits + body[e:]
    delta = len(digits) - (e - s)
    if delta > 0:
        trail = len(out) - len(out.rstrip(b" "))
        if trail < delta:
            return None, "数字变长但首行末尾没有可抵消的空白"
        out = out[:len(out) - delta]
    elif delta < 0:
        out += b" " * -delta
    patched = out + eol

    try:
        again = json.loads(patched)
    except ValueError:
        return None, "改写后首行不是合法 JSON"
    hb["end_byte_offset"] = new
    if again != obj or len(patched) != len(head):
        return None, "改写后首行内容不一致"
    return patched, ""


def scan_history_base(index: dict[str, list[str]], only: Optional[set] = None) -> list[dict]:
    results = []
    targets: dict[str, Optional[tuple[dict[int, int], int]]] = {}
    for key in sorted(index):
        if only is not None and key not in only:
            continue
        paths = sorted({os.path.realpath(p) for p in index[key]})
        if len(paths) != 1:
            continue  # 数据库扫描已经报告“多个日志文件对应同一 ID”
        path = paths[0]
        try:
            head = read_head(path)
        except Exception as e:
            results.append({"file": path, "segment": key, **skip(f"读取首行失败: {e}")})
            continue
        if b'"history_base"' not in head:
            continue
        base: dict[str, Any] = {"file": path, "segment": key}
        try:
            hb = history_base_of(json.loads(head))
        except ValueError:
            results.append({**base, **skip("首行不是合法 JSON")})
            continue
        if hb is None:
            continue  # 只是在字符串里出现了这个词
        old, ordinal, tid = hb.get("end_byte_offset"), hb.get("end_ordinal_exclusive"), hb.get("thread_id")
        if not (isinstance(old, int) and isinstance(ordinal, int) and isinstance(tid, str)):
            results.append({**base, **skip("history_base 字段不完整")})
            continue
        base.update(target_thread=tid, old=old, ordinal=ordinal)
        tfiles = sorted({os.path.realpath(p) for p in index.get(tid.lower(), [])})
        if len(tfiles) != 1:
            results.append({**base, **skip("上一段日志找不到或不唯一")})
            continue
        tpath = tfiles[0]
        base["target"] = tpath
        if tpath not in targets:
            data = read_rollout(tpath)
            if data and not data.endswith(b"\n"):
                targets[tpath] = None
            else:
                starts = line_starts(data)
                pos, _ = ordinal_positions(data, starts)
                targets[tpath] = None if pos is None else (pos, starts[1] if len(starts) > 1 else 0)
        info = targets[tpath]
        if info is None:
            results.append({**base, **skip("上一段日志末行不完整或 ordinal 不递增")})
            continue
        pos, head_len = info
        expected = pos.get(ordinal)
        if expected is None:
            results.append({**base, **skip("上一段日志里找不到该 ordinal")})
            continue
        base["new"] = expected
        k = expected - old
        if k == 0:
            results.append({**base, "status": "aligned"})
            continue
        if k < 0 or k > head_len:
            results.append({**base, **skip("错位量超出范围", shift=k)})
            continue
        _, reason = history_base_patch(head, expected)
        if reason:
            results.append({**base, **skip(reason, shift=k)})
            continue
        st = os.stat(path)
        results.append({**base, "status": "repair", "shift": k, "size": st.st_size,
                        "mtime_ns": st.st_mtime_ns, "sha256": sha256_file(path)})
    return results


def rewrite_history_base(home: pathlib.Path, fix: dict, backup_root: pathlib.Path) -> dict:
    path = fix["file"]
    st = os.stat(path)
    if (st.st_size, st.st_mtime_ns) != (fix["size"], fix["mtime_ns"]) or sha256_file(path) != fix["sha256"]:
        raise RuntimeError("扫描后日志被改动过")
    with open(path, "rb") as f:
        raw = f.read()
    compressed = raw[:4] == ZSTD_MAGIC
    data = decompress(raw) if compressed else raw
    head_end = data.find(b"\n") + 1
    patched, reason = history_base_patch(data[:head_end], fix["new"])
    if patched is None:
        raise RuntimeError(reason)
    new_data = patched + data[head_end:]
    payload = compress(new_data) if compressed else new_data

    rel = os.path.relpath(path, home)
    backup = backup_root / (rel if not rel.startswith("..") else os.path.join("external", os.path.basename(path)))
    backup.parent.mkdir(parents=True, exist_ok=True)
    shutil.copy2(path, backup)
    if sha256_file(str(backup)) != fix["sha256"]:
        raise RuntimeError("备份文件校验失败")
    replace_file(path, payload, st)
    return {"file": path, "backup": str(backup), "old": fix["old"], "new": fix["new"],
            "sha256_before": fix["sha256"], "sha256_after": sha256_bytes(payload)}


# ---------------------------------------------------------------- 报告、写入、还原

def summarize(results: list[dict]):
    status = collections.Counter(r["status"] for r in results)
    repairs = [r for r in results if r["status"] == "repair"]
    print("== 数据库偏移：线程状态")
    print(f"   已对齐 {status['aligned']}  待修复 {status['repair']}  "
          f"跳过 {status['skip']}  无日志 {status['orphan']}")
    segments = sum(1 for r in results if r.get("segment"))
    not_in_state = sum(1 for r in results if r.get("path") and not r.get("in_state"))
    print(f"== 分段日志 {segments} 个，其中 state_5 未单独登记的分段 {not_in_state} 个")
    modes = collections.Counter(r["ordinal_mode"] for r in results if "ordinal_mode" in r)
    print("== 日志 ordinal 字段 (implicit=没有, partial=部分行有, explicit=每行都有):", dict(modes))
    if repairs:
        shifts = collections.Counter(r["shift"] for r in repairs)
        print("== 待修复线程的错位量 (k: 线程数):", dict(sorted(shifts.items())))
        kinds = collections.Counter(f["kind"] for r in repairs for f in r["fixes"])
        print(f"== 待修改偏移 {sum(kinds.values())} 条:",
              {COLUMNS[k][1]: n for k, n in sorted(kinds.items())})
    reasons = collections.Counter(r["reason"] for r in results if r["status"] in ("skip", "orphan"))
    if reasons:
        print("== 跳过原因")
        for reason, n in reasons.most_common():
            print(f"   {reason}: {n}")


def summarize_history_base(logs: list[dict]):
    status = collections.Counter(r["status"] for r in logs)
    print("== 分段首行的上一段结束位置 (history_base.end_byte_offset)")
    print(f"   已对齐 {status['aligned']}  待修复 {status['repair']}  跳过 {status['skip']}")
    repairs = [r for r in logs if r["status"] == "repair"]
    if repairs:
        print("   待修复错位量 (k: 处数):", dict(sorted(collections.Counter(r["shift"] for r in repairs).items())))
    reasons = collections.Counter(r["reason"] for r in logs if r["status"] == "skip")
    for reason, n in reasons.most_common():
        print(f"   跳过：{reason}: {n}")


def write_json(path, obj):
    path = pathlib.Path(path)
    tmp = path.with_name(path.name + ".tmp")
    with open(tmp, "w", encoding="utf-8") as f:
        json.dump(obj, f, ensure_ascii=False, indent=1)
        f.flush()
        os.fsync(f.fileno())
    os.replace(tmp, path)


def update_offset(conn: sqlite3.Connection, change: dict, frm: int, to: int) -> int:
    table, col, by_turn = COLUMNS[change["kind"]]
    if by_turn:
        cur = conn.execute(
            f"UPDATE {table} SET {col} = ? WHERE thread_id = ? AND turn_id = ? AND {col} = ?",
            (to, change["thread"], change["turn"], frm))
    else:
        cur = conn.execute(
            f"UPDATE {table} SET {col} = ? WHERE thread_id = ? AND {col} = ?",
            (to, change["thread"], frm))
    return cur.rowcount


def write_changes(home: pathlib.Path, changes: list[dict], forward: bool):
    """整批放在一个事务里；任何一条当前值不符合预期都回滚全部。"""
    conn = connect(home, HIST_DB, write=True)
    try:
        conn.execute("PRAGMA busy_timeout = 5000")
        conn.execute("BEGIN IMMEDIATE")
        try:
            for c in changes:
                frm, to = (c["old"], c["new"]) if forward else (c["new"], c["old"])
                n = update_offset(conn, c, frm, to)
                if n != 1:
                    raise RuntimeError(
                        f"{c['thread']} {COLUMNS[c['kind']][1]} turn={c['turn']} "
                        f"当前值不是 {frm}（影响 {n} 行），已回滚全部改动")
            conn.execute("COMMIT")
        except BaseException:
            conn.execute("ROLLBACK")
            raise
        conn.execute("PRAGMA wal_checkpoint(TRUNCATE)")
    finally:
        conn.close()


def apply(home: pathlib.Path, results: list[dict], logs: list[dict], args,
          only: Optional[set] = None) -> int:
    repairs = [r for r in results if r["status"] == "repair"]
    log_repairs = [r for r in logs if r["status"] == "repair"]
    if not repairs and not log_repairs:
        print("\n没有需要修复的偏移，未做任何修改。")
        return 0
    require_codex_stopped(args)
    for r in repairs:
        st = os.stat(r["path"])
        if (st.st_size, st.st_mtime_ns) != (r["size"], r["mtime_ns"]):
            die(f"扫描后日志被改动过：{r['path']}，未做任何修改")

    stamp = dt.datetime.now().strftime("%Y%m%d-%H%M%S")
    backups = home / "backups"
    backups.mkdir(parents=True, exist_ok=True)
    workdir = backups / f"codex_offset_repair-{stamp}"
    suffix = 1
    while True:
        try:
            workdir.mkdir()
            break
        except FileExistsError:
            suffix += 1
            workdir = backups / f"codex_offset_repair-{stamp}-{suffix}"
    write_json(workdir / "plan.json", {"threads": results, "history_base": logs})

    if repairs and not args.no_db_backup:
        hist_path = home / HIST_DB
        need = sum(p.stat().st_size for p in (hist_path, home / f"{HIST_DB}-wal") if p.exists())
        free = shutil.disk_usage(workdir).free
        if free < need + (512 << 20):
            die(f"磁盘空间不足以备份 {HIST_DB}（约需 {need >> 20} MiB，可用 {free >> 20} MiB）；"
                f"可加 --no-db-backup 只保留撤销文件")
        print(f"\n正在备份 {HIST_DB} 到 {workdir} ...", file=sys.stderr)
        src, dst = connect(home, HIST_DB), sqlite3.connect(str(workdir / HIST_DB))
        try:
            src.backup(dst)
        finally:
            dst.close()
            src.close()

    changes = [{"kind": f["kind"], "thread": r["thread"], "turn": f["turn"],
                "old": f["old"], "new": f["new"]} for r in repairs for f in r["fixes"]]
    undo_path = workdir / "undo.json"
    undo = {"codex_home": str(home), "db": HIST_DB, "changes": changes, "log_files": []}
    write_json(undo_path, undo)

    if changes:
        write_changes(home, changes, forward=True)
        print(f"\n已写入 {len(changes)} 条数据库偏移，涉及 {len(repairs)} 个线程。")
    for fix in log_repairs:
        try:
            entry = rewrite_history_base(home, fix, workdir / "rollouts")
        except Exception as e:
            print(f"改写 {fix['file']} 失败：{e}。已完成的改动可用 --restore {undo_path} 还原。",
                  file=sys.stderr)
            return 2
        undo["log_files"].append(entry)
        write_json(undo_path, undo)
    if log_repairs:
        print(f"已改写 {len(log_repairs)} 个分段日志首行的 history_base.end_byte_offset（等长，保留修改时间）。")

    index = rollout_index(home)
    repaired_threads = {r["thread"] for r in repairs}
    aligned_before = {r["thread"] for r in results if r["status"] == "aligned"}
    recheck = repaired_threads | ({r["segment"] for r in log_repairs} & aligned_before)
    after = scan(home, only=recheck, progress=False, index=index)
    after_logs = scan_history_base(index, only)
    write_json(workdir / "verify.json", {"threads": after, "history_base": after_logs})
    fixed_files = {r["file"] for r in log_repairs}
    bad = [r for r in after if r["status"] != "aligned"]
    bad += [r for r in after_logs if r["status"] == "repair" or
            (r["file"] in fixed_files and r["status"] != "aligned")]
    if bad:
        print(f"复核失败：{len(bad)} 处修复后仍未对齐，见 {workdir / 'verify.json'}。"
              f"可用 --restore {undo_path} 还原。", file=sys.stderr)
        return 2
    print(f"复核通过：{len(after)} 个线程的数据库偏移、{len(fixed_files)} 处 history_base 全部落在对应 ordinal 的行首。")
    print(f"备份和撤销文件：{workdir}")
    return 0


def restore(home: pathlib.Path, undo_path: str, args) -> int:
    with open(undo_path, encoding="utf-8") as f:
        doc = json.load(f)
    if pathlib.Path(doc.get("codex_home", "")).resolve() != home:
        die(f"撤销文件属于 {doc.get('codex_home')}，与 --codex-home {home} 不一致")
    require_codex_stopped(args)
    todo = []
    for e in doc.get("log_files", []):  # 先核对全部日志，任何一份对不上都不动
        cur = sha256_file(e["file"])
        if cur == e["sha256_before"]:
            continue
        if cur != e["sha256_after"]:
            die(f"{e['file']} 在修复后又被改动过，未做任何还原")
        if sha256_file(e["backup"]) != e["sha256_before"]:
            die(f"备份文件 {e['backup']} 校验失败，未做任何还原")
        todo.append(e)
    if doc.get("changes"):
        write_changes(home, doc["changes"], forward=False)
    for e in todo:
        with open(e["backup"], "rb") as f:
            payload = f.read()
        replace_file(e["file"], payload, os.stat(e["backup"]))
    print(f"已还原 {len(doc.get('changes', []))} 条数据库偏移、{len(todo)} 个日志文件。")
    return 0


def main() -> int:
    ap = argparse.ArgumentParser(description="纠正 Codex 历史索引和分段日志中因首行改写而错位的字节偏移")
    ap.add_argument("--codex-home", default=os.environ.get("CODEX_HOME") or "~/.codex")
    mode = ap.add_mutually_exclusive_group()
    mode.add_argument("--apply", action="store_true", help="备份后写入并复核")
    mode.add_argument("--restore", metavar="UNDO_JSON", help="按撤销文件还原")
    ap.add_argument("--thread", action="append", help="只处理指定线程（会话或分段 ID），可重复")
    ap.add_argument("--report", default=os.path.join(tempfile.gettempdir(), "codex_offset_repair_plan.json"),
                    help="预览明细输出位置")
    ap.add_argument("--no-db-backup", action="store_true", help="不做整库备份，只保留撤销文件")
    ap.add_argument("--skip-process-check", action="store_true", help="跳过 Codex 进程检查（仅用于私有副本）")
    args = ap.parse_args()

    home = pathlib.Path(os.path.expanduser(args.codex_home)).resolve()
    if args.restore:
        return restore(home, args.restore, args)
    check_schema(home)
    if args.apply:
        require_codex_stopped(args)
    only = {t.lower() for t in args.thread} if args.thread else None
    index = rollout_index(home)
    results = scan(home, only, index=index)
    logs = scan_history_base(index, only)
    summarize(results)
    summarize_history_base(logs)
    if not args.apply:
        write_json(args.report, {"threads": results, "history_base": logs})
        print(f"\n只读预览，未做任何修改。明细：{args.report}")
        print("确认后加 --apply 写入。")
        return 0
    return apply(home, results, logs, args, only)


if __name__ == "__main__":
    sys.exit(main())
