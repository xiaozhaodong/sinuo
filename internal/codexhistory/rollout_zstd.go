package codexhistory

import (
	"bytes"
	"context"
	"errors"
	"io"

	"github.com/klauspost/compress/zstd"
)

// 仅支持一个无字典的标准帧，避免丢弃附加帧或不透明的帧数据。
const maxCompressedRollout = 64 << 20

var errRolloutCompression = errors.New("压缩日志格式无法安全写回")

func decodeRollout(ctx context.Context, raw []byte) ([]byte, error) {
	if !singleRolloutZstdFrame(raw) {
		return nil, errRolloutCompression
	}
	decoder, err := zstd.NewReader(bytes.NewReader(raw), zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxMemory(maxCompressedRollout),
		zstd.WithDecoderMaxWindow(maxCompressedRollout))
	if err != nil {
		return nil, errRolloutCompression
	}
	defer decoder.Close()
	data, err := io.ReadAll(io.LimitReader(rolloutReader{ctx, decoder}, maxCompressedRollout+1))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || len(data) > maxCompressedRollout {
		return nil, errRolloutCompression
	}
	return data, nil
}

func encodeRollout(ctx context.Context, head, tail []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(head)+len(tail) > maxCompressedRollout {
		return nil, errRolloutCompression
	}
	var encoded bytes.Buffer
	encoder, err := zstd.NewWriter(&encoded, zstd.WithEncoderConcurrency(1), zstd.WithEncoderCRC(true))
	if err != nil {
		return nil, err
	}
	_, writeErr := io.Copy(encoder, rolloutReader{ctx, io.MultiReader(bytes.NewReader(head), bytes.NewReader(tail))})
	if err := errors.Join(writeErr, encoder.Close()); err != nil {
		return nil, err
	}
	if encoded.Len() > maxCompressedRollout {
		return nil, errRolloutCompression
	}
	decoded, err := decodeRollout(ctx, encoded.Bytes())
	if err != nil {
		return nil, err
	}
	if len(decoded) != len(head)+len(tail) || !bytes.Equal(decoded[:len(head)], head) || !bytes.Equal(decoded[len(head):], tail) {
		return nil, errRolloutCompression
	}
	return encoded.Bytes(), nil
}

func singleRolloutZstdFrame(raw []byte) bool {
	var header zstd.Header
	if len(raw) > maxCompressedRollout || header.Decode(raw) != nil || header.Skippable || header.DictionaryID != 0 || header.FrameContentSize > maxCompressedRollout {
		return false
	}
	remaining := raw[header.HeaderSize:]
	for len(remaining) >= 3 {
		block := uint32(remaining[0]) | uint32(remaining[1])<<8 | uint32(remaining[2])<<16
		size := int(block >> 3)
		switch (block >> 1) & 3 {
		case 1: // RLE 块只存一个字节。
			size = 1
		case 3:
			return false
		}
		if size > len(remaining)-3 {
			return false
		}
		remaining = remaining[3+size:]
		if block&1 != 0 {
			if header.HasCheckSum {
				return len(remaining) == 4
			}
			return len(remaining) == 0
		}
	}
	return false
}
