//go:build darwin

#import "bridge.h"
#import <CoreFoundation/CoreFoundation.h>
#import <IOKit/pwr_mgt/IOPMLib.h>
#include <pthread.h>

static pthread_mutex_t gPowerLock = PTHREAD_MUTEX_INITIALIZER;
static IOPMAssertionID gPowerAssertionID = kIOPMNullAssertionID;
static int gPowerActive = 0;
static int gPowerPreventDisplay = 0;

int cg_set_prevent_sleep(int active, int prevent_display) {
    pthread_mutex_lock(&gPowerLock);

    if (!active) {
        if (gPowerActive && gPowerAssertionID != kIOPMNullAssertionID) {
            IOPMAssertionRelease(gPowerAssertionID);
        }
        gPowerAssertionID = kIOPMNullAssertionID;
        gPowerActive = 0;
        gPowerPreventDisplay = 0;
        pthread_mutex_unlock(&gPowerLock);
        return 1;
    }

    int wantDisplay = prevent_display ? 1 : 0;
    if (gPowerActive && gPowerAssertionID != kIOPMNullAssertionID && gPowerPreventDisplay == wantDisplay) {
        pthread_mutex_unlock(&gPowerLock);
        return 1;
    }

    CFStringRef assertionType = wantDisplay
        ? kIOPMAssertionTypePreventUserIdleDisplaySleep
        : kIOPMAssertionTypePreventUserIdleSystemSleep;
    IOPMAssertionID newID = kIOPMNullAssertionID;
    IOReturn kr = IOPMAssertionCreateWithName(
        assertionType,
        kIOPMAssertionLevelOn,
        CFSTR("ClipGear Keep Awake"),
        &newID
    );
    if (kr != kIOReturnSuccess) {
        pthread_mutex_unlock(&gPowerLock);
        return 0;
    }

    if (gPowerActive && gPowerAssertionID != kIOPMNullAssertionID) {
        IOPMAssertionRelease(gPowerAssertionID);
    }
    gPowerAssertionID = newID;
    gPowerActive = 1;
    gPowerPreventDisplay = wantDisplay;
    pthread_mutex_unlock(&gPowerLock);
    return 1;
}
