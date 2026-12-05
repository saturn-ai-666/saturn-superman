package ios

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// patchWDASource adds the Duo rotation workaround to the released WDA source
// after its tree hash has been checked. The workaround belongs in WDA because
// the orientation-picker-control event must be dispatched from the iOS test
// process; the desktop HTTP client cannot synthesize that vendor HID payload.
func patchWDASource(dir string) error {
	p := filepath.Join(dir, "WebDriverAgentLib", "Categories", "XCUIDevice+FBRotation.m")
	b, err := os.ReadFile(p)
	if err != nil {
		return fmt.Errorf("read WebDriverAgent rotation source: %w", err)
	}
	out, err := patchWDARotationSource(b)
	if err != nil {
		return err
	}
	if string(out) == string(b) {
		return nil
	}
	if err := os.WriteFile(p, out, 0o644); err != nil {
		return fmt.Errorf("write WebDriverAgent rotation source: %w", err)
	}
	return nil
}

func patchWDARotationSource(src []byte) ([]byte, error) {
	s := string(src)
	if strings.Contains(s, "FBDispatchDuoOrientation") {
		return src, nil
	}

	const oldImports = `#import "XCUIDevice+FBRotation.h"

#import "FBConfiguration.h"`
	const newImports = `#import "XCUIDevice+FBRotation.h"

#import <dlfcn.h>
#import <mach/mach_time.h>

#import "FBConfiguration.h"
#import "FBLogger.h"
#import "FBRunLoopSpinner.h"
#import "FBScreen.h"
#import "FBSession.h"
#import "XCUIScreen.h"
#import "XCUIDevice+FBHinge.h"`
	if !strings.Contains(s, oldImports) {
		return nil, fmt.Errorf("WebDriverAgent rotation source has an unsupported import layout")
	}
	s = strings.Replace(s, oldImports, newImports, 1)

	const oldSet = `- (BOOL)fb_setDeviceInterfaceOrientation:(UIDeviceOrientation)orientation
{
  XCUIApplication *application = XCUIApplication.fb_activeApplication;
  [XCUIDevice sharedDevice].orientation = orientation;
  return [self waitUntilInterfaceIsAtOrientation:orientation application:application];
}`
	const newSet = `// Work around XCTest updating Duo device orientation without rotating the app.
// The vendor event is verified on the Duo simulator; physical-device support
// depends on the iOS build exposing the same receiver.
static BOOL FBDispatchDuoOrientation(UIDeviceOrientation orientation)
{
  XCUIScreen *screen = [FBScreen currentScreenWithError:nil];
  if (nil == screen) {
    return NO;
  }
  NSString *value;
  switch (orientation) {
    case UIDeviceOrientationPortrait:
      value = screen.isMainScreen ? @"portrait" : @"landscape-left";
      break;
    case UIDeviceOrientationLandscapeLeft:
      value = screen.isMainScreen ? @"landscape-left" : @"pud";
      break;
    case UIDeviceOrientationLandscapeRight:
      value = screen.isMainScreen ? @"landscape-right" : @"portrait";
      break;
    case UIDeviceOrientationPortraitUpsideDown:
      value = screen.isMainScreen ? @"pud" : @"landscape-right";
      break;
    case UIDeviceOrientationUnknown:
    case UIDeviceOrientationFaceUp:
    case UIDeviceOrientationFaceDown:
    default:
      return NO;
  }

  static CFDataRef (*serialize)(CFTypeRef, CFOptionFlags);
  static CFTypeRef (*createEvent)(CFAllocatorRef, uint64_t, uint32_t, uint32_t,
                                  uint32_t, uint8_t *, CFIndex, uint32_t);
  static CFTypeRef (*createClient)(CFAllocatorRef);
  static void (*dispatchEvent)(CFTypeRef, CFTypeRef);
  static dispatch_once_t onceToken;
  dispatch_once(&onceToken, ^{
    void *handle = dlopen("/System/Library/Frameworks/IOKit.framework/IOKit", RTLD_LAZY);
    if (NULL != handle) {
      serialize = (CFDataRef (*)(CFTypeRef, CFOptionFlags))dlsym(handle, "IOCFSerialize");
      createEvent = (CFTypeRef (*)(CFAllocatorRef, uint64_t, uint32_t, uint32_t,
                                  uint32_t, uint8_t *, CFIndex, uint32_t))dlsym(handle, "IOHIDEventCreateVendorDefinedEvent");
      createClient = (CFTypeRef (*)(CFAllocatorRef))dlsym(handle, "IOHIDEventSystemClientCreate");
      dispatchEvent = (void (*)(CFTypeRef, CFTypeRef))dlsym(handle, "IOHIDEventSystemClientDispatchEvent");
    }
  });
  if (NULL == serialize || NULL == createEvent || NULL == createClient || NULL == dispatchEvent) {
    return NO;
  }
  NSDictionary *payload = @{
    @"provider": @"com.apple.Virtualization.VirtualMachines",
    @"source": @"orientation-picker-control",
    @"type": @"enum",
    @"value": value,
  };
  CFDataRef data = serialize((__bridge CFTypeRef)payload, 1);
  if (NULL == data) {
    return NO;
  }
  CFTypeRef event = createEvent(kCFAllocatorDefault, mach_absolute_time(), 0xff61, 0x5b, 0,
                                (uint8_t *)CFDataGetBytePtr(data), CFDataGetLength(data), 0);
  CFRelease(data);
  CFTypeRef client = createClient(kCFAllocatorDefault);
  BOOL canDispatch = NULL != event && NULL != client;
  if (canDispatch) {
    dispatchEvent(client, event);
  }
  if (NULL != event) {
    CFRelease(event);
  }
  if (NULL != client) {
    CFRelease(client);
  }
  return canDispatch;
}

static UIInterfaceOrientation FBInterfaceOrientationFromDeviceOrientation(UIDeviceOrientation orientation);

- (BOOL)fb_setDeviceInterfaceOrientation:(UIDeviceOrientation)orientation
{
  BOOL supportsHinge = self.fb_supportsHingeAngleReading;
  XCUIApplication *application = XCUIApplication.fb_activeApplication;
  if (supportsHinge) {
    application = FBSession.activeSession.activeApplication ?: application;
  }
  [XCUIDevice sharedDevice].orientation = orientation;
#if TARGET_OS_SIMULATOR
  if (!supportsHinge) {
    return [self waitUntilInterfaceIsAtOrientation:orientation application:application];
  }
#else
  if ([self waitUntilInterfaceIsAtOrientation:orientation application:application]) {
    return YES;
  }
  if (!supportsHinge) {
    return NO;
  }
  [FBLogger logFmt:@"XCTest did not rotate the app on a physical Duo device; trying the vendor HID orientation event."];
#endif
  if (!FBDispatchDuoOrientation(orientation)) {
    return NO;
  }
  BOOL reachedOrientation = [[[FBRunLoopSpinner new] timeout:5.0] spinUntilTrue:^BOOL{
    return application.interfaceOrientation == FBInterfaceOrientationFromDeviceOrientation(orientation);
  }];
  return reachedOrientation
    && [self waitUntilInterfaceIsAtOrientation:orientation application:application];
}`
	if !strings.Contains(s, oldSet) {
		return nil, fmt.Errorf("WebDriverAgent rotation source has an unsupported orientation method")
	}
	s = strings.Replace(s, oldSet, newSet, 1)

	const oldRotation = `- (BOOL)fb_setDeviceRotation:(NSDictionary *)rotationObj
{
  NSArray<NSNumber *> *keysForRotationObj = [self.fb_rotationMapping allKeysForObject:rotationObj];
  if (keysForRotationObj.count == 0) {
    return NO;
  }
  UIDeviceOrientation orientation = (UIDeviceOrientation)keysForRotationObj.firstObject.integerValue;
  XCUIApplication *application = XCUIApplication.fb_activeApplication;
  [XCUIDevice sharedDevice].orientation = orientation;
  return [self waitUntilInterfaceIsAtOrientation:orientation application:application];
}`
	const newRotation = `- (BOOL)fb_setDeviceRotation:(NSDictionary *)rotationObj
{
  NSArray<NSNumber *> *keysForRotationObj = [self.fb_rotationMapping allKeysForObject:rotationObj];
  if (keysForRotationObj.count == 0) {
    return NO;
  }
  UIDeviceOrientation orientation = (UIDeviceOrientation)keysForRotationObj.firstObject.integerValue;
  return [self fb_setDeviceInterfaceOrientation:orientation];
}`
	if !strings.Contains(s, oldRotation) {
		return nil, fmt.Errorf("WebDriverAgent rotation source has an unsupported rotation method")
	}
	s = strings.Replace(s, oldRotation, newRotation, 1)
	return []byte(s), nil
}
