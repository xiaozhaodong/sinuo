package clientaccess

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

type restoreConfigMatch uint8

const (
	restoreConfigMismatch restoreConfigMatch = iota
	restoreConfigCleanedURL
	restoreConfigExact
)

// 保留现场前只核对本批改过的受管字段，用户新增的其他字段不影响基线判定。
func (m *Manager) syncKeptAccessBaseline(ctx context.Context, s *state, t *transaction, listener Listener, before, now accessSnapshot, beforeImages []configImage, nowByPath map[string]configImage) error {
	fieldsByPath := make(map[string][][]string)
	for _, rec := range t.Files {
		if !rec.Undo {
			for _, field := range rec.Fields {
				fieldsByPath[rec.LogicalPath] = append(fieldsByPath[rec.LogicalPath], field.Path)
			}
		}
	}
	matches := [2]restoreConfigMatch{restoreConfigExact, restoreConfigExact}
	for _, img := range beforeImages {
		fields := fieldsByPath[img.Path]
		if len(fields) == 0 {
			continue
		}
		other, ok := nowByPath[img.Path]
		if !ok {
			return fmt.Errorf("配置 %s 缺少对照快照，无法核对接管基线", img.Path)
		}
		_, raw, err := img.read()
		if err != nil {
			return err
		}
		if err := m.matchKeptConfigImages(ctx, listener, fields, raw, img.Raw, other.Raw, s.UndoStarted, &matches); err != nil {
			return fmt.Errorf("核对配置 %s 的接管基线失败: %w", img.Path, err)
		}
		delete(fieldsByPath, img.Path)
	}
	if len(fieldsByPath) > 0 {
		return errors.New("受管配置缺少还原快照，已保留恢复锁定")
	}

	if matches[0] == restoreConfigMismatch && matches[1] == restoreConfigMismatch {
		return errors.New("现场受管字段与两份快照均不符，已保留恢复锁定")
	}
	if matches[0] == matches[1] {
		old, restored := before.Baselines[t.BaselineKey], now.Baselines[t.BaselineKey]
		if (old != nil && old.Attached) != (restored != nil && restored.Attached) {
			return errors.New("现场受管字段无法区分接管状态，已保留恢复锁定")
		}
	}
	selected := before
	if matches[1] > matches[0] || (matches[0] == matches[1] && s.UndoStarted) {
		selected = now
	}
	return restoreAccessBaseline(s, selected)
}

func (m *Manager) matchKeptConfigImages(ctx context.Context, listener Listener, fields [][]string, live, before, now []byte, undoStarted bool, matches *[2]restoreConfigMatch) error {
	current, err := parseConfigDoc(live)
	if err != nil {
		return err
	}
	var docs [2]*configDoc
	for i, raw := range [2][]byte{before, now} {
		docs[i], err = parseConfigDoc(raw)
		if err != nil {
			return err
		}
	}
	for _, path := range fields {
		actual, err := current.field(path)
		if err != nil {
			return err
		}
		var expected [2]configValue
		for i, doc := range docs {
			expected[i], err = doc.field(path)
			if err != nil {
				return err
			}
		}
		for i, field := range expected {
			actualValue := actual.saved(path, false)
			if matches[i] == restoreConfigMismatch || actualValue.equal(field.saved(path, false)) {
				continue
			}
			matches[i] = restoreConfigMismatch
			// 保存失败后重试时，允许快照的已吊销地址已被这次收尾按字段清理。
			if slices.Equal(path, subscriptionAddress) && (i == 0 || undoStarted) {
				replacement, err := m.keptSubscriptionField(ctx, listener, field, expected[1-i])
				if err != nil {
					return err
				}
				if actualValue.equal(replacement.saved(path, false)) {
					matches[i] = restoreConfigCleanedURL
				}
			}
		}
	}
	return nil
}
