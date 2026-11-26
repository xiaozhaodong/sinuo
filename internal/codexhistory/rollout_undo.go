package codexhistory

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
)

type rolloutUndoPlan struct {
	currentHash string
	apply       rolloutIntent
	undo        rolloutIntent
	pending     bool
	finished    bool
	start, end  int
	original    []byte
}

func preflightUndoRollout(ctx context.Context, r Rollout, backupPath string) error {
	return inspectUndoRollout(ctx, r, backupPath, true)
}

func inspectUndoRollout(ctx context.Context, r Rollout, backupPath string, forWrite bool) error {
	disk, backup, err := openRolloutUndo(r, backupPath)
	if err != nil {
		return err
	}
	defer disk.root.Close()
	defer backup.root.Close()
	plan, err := planUndoRollout(ctx, r, disk, backup, forWrite)
	if err != nil || !forWrite || plan.finished {
		return err
	}
	return withPublicationLocks(ctx, r, true, 0, func() error { return nil })
}

func undoRollout(ctx context.Context, r Rollout, backupPath string) error {
	disk, backup, err := openRolloutUndo(r, backupPath)
	if err != nil {
		return err
	}
	defer disk.root.Close()
	defer backup.root.Close()
	plan, err := planUndoRollout(ctx, r, disk, backup, true)
	if err != nil {
		return err
	}
	if plan.finished {
		// 崩溃可能发生在意图落盘后、替换之前。仅清理能核对身份的临时文件。
		if intent, err := readRolloutIntent(backup, ".intent", r.AfterHash); err == nil {
			removeRolloutStage(disk, intent)
		}
		return nil
	}
	if r.Rewrite {
		return undoReplacementRollout(ctx, r, disk, backup, plan)
	}
	if !plan.pending {
		intent := rolloutIntent{Identity: r.Identity, Hash: r.BeforeHash, Start: plan.start, End: plan.end}
		if err := writeRolloutIntent(backup, ".undo", intent); err != nil {
			return err
		}
	}
	if err := writeRolloutWindow(ctx, disk, r, plan.currentHash, plan.start, plan.original[plan.start:plan.end], false); err != nil {
		return err
	}
	return checkRolloutDisk(ctx, disk, r.Identity, r.BeforeHash, &r, true)
}

func openRolloutUndo(r Rollout, backupPath string) (*rolloutDisk, *rolloutDisk, error) {
	if r.Action != "update" || !validRolloutHeadSize(r.HeadSize) {
		return nil, nil, errRolloutJournal
	}
	disk, err := openRecordedRollout(r)
	if err != nil {
		return nil, nil, err
	}
	backup, err := openRolloutBackup(backupPath)
	if err != nil {
		disk.root.Close()
		return nil, nil, err
	}
	return disk, backup, nil
}

func planUndoRollout(ctx context.Context, r Rollout, disk, backup *rolloutDisk, forWrite bool) (plan rolloutUndoPlan, retErr error) {
	file, err := disk.open(os.O_RDONLY)
	if err != nil {
		return plan, err
	}
	defer func() { retErr = errors.Join(retErr, file.finishRead()) }()
	if file.info.Mode().Perm() != r.Mode {
		return plan, errRolloutChanged
	}
	current := rolloutReader{ctx, file}
	if r.Rewrite {
		replacement, err := planUndoReplacement(ctx, r, backup, disk, file.identity, current)
		if err != nil || replacement.finished {
			return replacement, err
		}
		if err = checkRolloutForm(disk); err != nil {
			return plan, err
		}
		if !forWrite {
			return replacement, nil
		}
		_, err = replacementMetadata(file.File)
		if err == nil {
			err = checkWriterBinaries(r.Writers)
		}
		return replacement, err
	}
	if file.identity != r.Identity {
		return plan, errRolloutChanged
	}
	head := make([]byte, r.HeadSize)
	if _, err := io.ReadFull(current, head); err != nil {
		return plan, errors.Join(errRolloutChanged, err)
	}
	whole := sha256.New()
	tail := sha256.New()
	_, _ = whole.Write(head)
	if _, err := io.Copy(io.MultiWriter(whole, tail), current); err != nil {
		return plan, err
	}
	plan.currentHash = rolloutHash(whole)
	if plan.currentHash == r.BeforeHash {
		plan.finished = true
		return plan, nil
	}
	if err := checkRolloutForm(disk); err != nil {
		return plan, err
	}
	if forWrite {
		if err := checkWriterBinaries(r.Writers); err != nil {
			return plan, err
		}
	}
	if rolloutHash(tail) != r.TailHash {
		return plan, errRolloutChanged
	}
	plan.apply, err = readRolloutIntent(backup, ".intent", r.AfterHash)
	if err != nil || plan.apply.Identity != r.Identity || plan.apply.Stage != "" {
		return plan, errors.Join(errRolloutChanged, err)
	}
	line, err := loadRolloutBackupLine(backup, r)
	if err != nil {
		return plan, err
	}
	start, end := changedRolloutBytes(line.original, line.updated)
	if start != plan.apply.Start || end != plan.apply.End || start >= end {
		return plan, errRolloutJournal
	}
	plan.undo, err = readRolloutIntent(backup, ".undo", r.BeforeHash)
	if err == nil {
		plan.pending = true
		if plan.undo.Identity != r.Identity || plan.undo.Stage != "" || plan.undo.Start != start || plan.undo.End <= start || plan.undo.End > end {
			return plan, errRolloutJournal
		}
		start, end = plan.undo.Start, plan.undo.End
	} else if !errors.Is(err, os.ErrNotExist) {
		return plan, err
	}
	plan.start, plan.end, err = recoverableRolloutPatch(line, head, start, end, plan.pending)
	plan.original = line.original
	return plan, err
}

// 原位写入中断时，可写窗口只能是新字节的前缀和原字节的后缀。
// 若撤回也已开始，该窗口则只能是原字节的前缀和待撤回字节的后缀。
// 不相干的首行改动、后续消息追加和文件身份变化均视为冲突。
func recoverableRolloutPatch(line rolloutLine, actual []byte, start, end int, undoPending bool) (int, int, error) {
	first, last := end, start
	seenTrailing := false
	for idx, b := range actual {
		original, updated := line.original[idx], line.updated[idx]
		if idx < start || idx >= end || original == updated {
			if b != original {
				return 0, 0, errRolloutChanged
			}
			continue
		}
		if b != original && b != updated {
			return 0, 0, errRolloutChanged
		}
		if b == updated {
			first, last = min(first, idx), idx+1
		}
		trailing := b == original
		if undoPending {
			trailing = !trailing
		}
		if seenTrailing && !trailing {
			return 0, 0, errRolloutChanged
		}
		seenTrailing = seenTrailing || trailing
	}
	if first >= last {
		return 0, 0, errRolloutChanged
	}
	return first, last, nil
}

func planUndoReplacement(ctx context.Context, r Rollout, backup, disk *rolloutDisk, identity string, current io.Reader) (plan rolloutUndoPlan, err error) {
	plan.currentHash, err = rolloutFileDigest(ctx, current)
	if err != nil {
		return plan, err
	}
	if plan.currentHash == r.BeforeHash && identity == r.Identity {
		plan.finished = true
		return plan, nil
	}
	plan.undo, err = readRolloutIntent(backup, ".undo", r.BeforeHash)
	if err == nil {
		plan.pending = true
		if plan.currentHash == r.BeforeHash && identity == plan.undo.Identity {
			plan.finished = true
			return plan, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return plan, err
	}
	plan.apply, err = readRolloutIntent(backup, ".intent", r.AfterHash)
	if err != nil || identity != plan.apply.Identity || plan.currentHash != r.AfterHash || identity == r.Identity {
		return plan, errors.Join(errRolloutChanged, err)
	}
	if _, err := rolloutStage(disk, plan.apply); err != nil {
		return plan, err
	}
	if plan.pending {
		stage, err := rolloutStage(disk, plan.undo)
		if err != nil {
			return plan, err
		}
		return plan, verifyRolloutDisk(ctx, stage, plan.undo.Identity, r.BeforeHash, &r)
	}
	file, err := backup.open(os.O_RDONLY)
	if err != nil {
		return plan, err
	}
	defer file.Close()
	before, err := rolloutFileDigest(ctx, file)
	if err != nil || before != r.BeforeHash {
		return plan, errors.Join(errRolloutJournal, err)
	}
	return plan, nil
}

func undoReplacementRollout(ctx context.Context, r Rollout, disk, backup *rolloutDisk, plan rolloutUndoPlan) error {
	stage := plan.undo
	if !plan.pending {
		file, err := backup.open(os.O_RDONLY)
		if err != nil {
			return err
		}
		defer file.Close()
		stage, err = createRolloutStage(ctx, disk, r, file, r.BeforeHash)
		if err != nil {
			return err
		}
		if err := writeRolloutIntent(backup, ".undo", stage); err != nil {
			removeRolloutStage(disk, stage)
			return err
		}
		// 撤回意图落盘后保留临时文件，便于中断后核对并继续。
	}
	if err := installRolloutStage(ctx, r, disk, stage, plan.apply.Identity, r.AfterHash, false); err != nil {
		return err
	}
	return checkRolloutDisk(ctx, disk, stage.Identity, r.BeforeHash, &r, true)
}
