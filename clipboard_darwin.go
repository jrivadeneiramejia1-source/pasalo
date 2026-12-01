//go:build darwin

package main

import (
	"context"
	"os/exec"
	"path/filepath"
	"time"
)

const darwinClipboardJXA = `
ObjC.import('AppKit');
ObjC.import('Foundation');
var pb = $.NSPasteboard.generalPasteboard;
var items = pb.pasteboardItems;
var out = [];
if (items && items.count > 0) {
  for (var i = 0; i < items.count; i++) {
    var s = items.objectAtIndex(i).stringForType('public.file-url');
    if (s && !s.isNil()) {
      var u = $.NSURL.URLWithString(s);
      if (u && !u.isNil()) {
        var fu = u.filePathURL;
        var p = (fu && !fu.isNil()) ? fu.path : u.path;
        if (p && !p.isNil()) out.push(ObjC.unwrap(p));
      }
    }
  }
}
JSON.stringify(out);
`

// clipboardFilePaths lee las rutas de archivos y carpetas copiados con ⌘C en Finder
// mediante NSPasteboard (JXA) sin copiar ningún byte del disco.
func clipboardFilePaths() ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "osascript", "-l", "JavaScript", "-e", darwinClipboardJXA).Output()
	if err != nil {
		return nil, nil
	}
	return parseClipboardPathsJSON(out), nil
}

func openFolder(path string) {
	_ = exec.Command("open", filepath.Clean(path)).Start()
}
