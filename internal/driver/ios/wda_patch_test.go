package ios

import (
	"strings"
	"testing"
)

func TestPatchWDARotationSource(t *testing.T) {
	src := []byte(`#import "XCUIDevice+FBRotation.h"

#import "FBConfiguration.h"
#import "XCUIApplication.h"

- (BOOL)fb_setDeviceInterfaceOrientation:(UIDeviceOrientation)orientation
{
  XCUIApplication *application = XCUIApplication.fb_activeApplication;
  [XCUIDevice sharedDevice].orientation = orientation;
  return [self waitUntilInterfaceIsAtOrientation:orientation application:application];
}

- (BOOL)fb_setDeviceRotation:(NSDictionary *)rotationObj
{
  NSArray<NSNumber *> *keysForRotationObj = [self.fb_rotationMapping allKeysForObject:rotationObj];
  if (keysForRotationObj.count == 0) {
    return NO;
  }
  UIDeviceOrientation orientation = (UIDeviceOrientation)keysForRotationObj.firstObject.integerValue;
  XCUIApplication *application = XCUIApplication.fb_activeApplication;
  [XCUIDevice sharedDevice].orientation = orientation;
  return [self waitUntilInterfaceIsAtOrientation:orientation application:application];
}
`)

	patched, err := patchWDARotationSource(src)
	if err != nil {
		t.Fatal(err)
	}
	got := string(patched)
	for _, want := range []string{
		"FBDispatchDuoOrientation",
		"orientation-picker-control",
		"FBSession.activeSession.activeApplication",
		"return [self fb_setDeviceInterfaceOrientation:orientation];",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("patched WDA source lacks %q", want)
		}
	}
	again, err := patchWDARotationSource(patched)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != got {
		t.Fatal("patch is not idempotent")
	}
}
