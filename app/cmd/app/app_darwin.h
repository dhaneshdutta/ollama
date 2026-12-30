#import <Cocoa/Cocoa.h>
#import <Security/Security.h>
#include <stddef.h>
#include <stdint.h>

@interface AppDelegate : NSObject <NSApplicationDelegate>
- (void)applicationDidFinishLaunching:(NSNotification *)aNotification;
@end

enum AppMove
{
    CannotMove,
    UserDeclinedMove,
    MoveCompleted,
    AlreadyMoved,
    LoginSession,
    PermissionDenied,
    MoveError,
};

void run(bool startHidden);
typedef struct {
    int pid;
    int64_t started_at;
} AppProcessIdentity;
bool otherOllamaProcesses(AppProcessIdentity **processes, size_t *count);
enum AppMove askToMoveToApplications();
int createSymlinkWithAuthorization();
int installSymlink(const char *cliPath);
extern void Restart();
// extern void Quit();
void StartUI(const char *path);
void ShowUI();
void StopUI();
void CloseChats();
void StartUpdate();
void darwinStartHiddenTasks();
void darwinShowPendingUpdate();
bool launchApp(const char *appPath);
void setUpdateState(bool available, bool installing);
void showUpdateError(const char *text);
void quit();
void registerSelfAsLoginItem(bool firstTimeRun);
void unregisterSelfFromLoginItem();
void handleConnectURL();
