#ifndef SINUO_TRAY_PANEL_DARWIN_H
#define SINUO_TRAY_PANEL_DARWIN_H

#include <stddef.h>

#ifdef __cplusplus
extern "C" {
#endif

// 既有窗口与电源生命周期钩子（迁移自 app_tray_darwin.go，配合 ARC 统一编译）
void traySetWindowVisible(void *ptr, int visible);
void trayObservePowerOff(void);
int trayIsPowerOff(void);
void trayActivateForDialog(void);
int trayReduceMotion(void);

// B1 原生控制中心托盘菜单接口
void trayPanelInstallHooks(void);
int trayPanelHasPermanentMenu(void);
void trayPanelRegisterIcon(const char *name, const unsigned char *pngBytes, int length);
void trayPanelSetModel(const char *jsonBytes, int length);
char *trayPanelInspectMenuForTest(const char *jsonBytes, int length);
char *trayPanelTestRevealCardCopyForTest(const char *token, const char *entryID, const char *masked);

// Go 侧导出的回调（由 tray_panel_darwin.m 触发）
extern void goTrayPanelAction(char *actionJSON);
extern int goTrayPanelCopyText(char *text);
extern void goTrayPanelRefreshBeforeOpen(void);
extern char *goTrayPanelRevealPrivacyValue(char *token, char *entryID);
extern char *goTrayPanelCopyPrivacyValue(char *token, char *entryID);

#ifdef __cplusplus
}
#endif

#endif
