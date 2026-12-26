package privacy

import engine "sinuo/internal/privacy"

// ListPrivacyRestoreDictionary 分页读取当前进程的占位符、掩码和实际交付次数。
func (api API) ListPrivacyRestoreDictionary(offset, limit int) (engine.RestoreDictionaryPage, error) {
	d, release := api.read()
	defer release()
	svc, err := d.service()
	if err != nil {
		return engine.RestoreDictionaryPage{}, err
	}
	return svc.ListRestoreDictionary(offset, limit)
}

// RevealPrivacyRestoreValue 按占位符和本次驻留标识读取单项原值。
func (api API) RevealPrivacyRestoreValue(token, entryID string) (string, error) {
	d, release := api.read()
	defer release()
	svc, err := d.service()
	if err != nil {
		return "", err
	}
	return svc.RevealRestoreValue(token, entryID)
}

// ClearPrivacyRestoreDictionary 清空后续请求使用的内存回填字典。
func (api API) ClearPrivacyRestoreDictionary() error {
	d, release := api.read()
	svc, err := d.service()
	if err == nil {
		err = svc.ClearRestoreDictionary()
	}
	release()
	if err != nil {
		return err
	}
	api.notify(map[string]any{"dict_cleared": true})
	return nil
}
