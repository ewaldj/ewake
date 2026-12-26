package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>

static void ewakeBadge(int n) {
	dispatch_async(dispatch_get_main_queue(), ^{
		[[NSApp dockTile] setBadgeLabel:n > 0 ? [NSString stringWithFormat:@"%d", n] : nil];
	});
}
*/
import "C"

func setBadge(n int) { C.ewakeBadge(C.int(n)) }
