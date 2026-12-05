package agents

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"time"
)

// An MCP bundle (.mcpb) installs an MCP server in Claude Desktop with a
// double-click: a zip with manifest.json at its root
// (https://github.com/modelcontextprotocol/mcpb). Superman's does not carry
// Superman, which is an app of its own that agents share: it starts the Superman
// installed on the computer. On macOS a small launcher does, looking in
// Applications, ~/Applications and for the cask's supermanctl; on Windows the
// bundle names the installer's Superman.exe.

// BundleTool is a tool the bundle's manifest lists for Claude Desktop to
// show.
type BundleTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// BundleOptions say what goes in a bundle.
type BundleOptions struct {
	Version string
	Icon    []byte // PNG
	Tools   []BundleTool
	// Command, when set, is the Superman the bundle starts: a bundle made for
	// this computer (GOOS) alone. Empty is the release's bundle, which
	// finds Superman where its installers put it, on macOS and Windows.
	Command string
	GOOS    string
}

// launcher finds the installed Superman and starts its MCP server; $SUPERMAN,
// which the person may set in the extension's settings in Claude Desktop
// (or a bundle made for this computer sets), comes first.
const launcher = `#!/bin/sh
# Starts the Superman installed on this computer as an MCP server for Claude Desktop.
for p in "$SUPERMAN" /Applications/Superman.app/Contents/MacOS/Superman "$HOME/Applications/Superman.app/Contents/MacOS/Superman"; do
	case $p in /*) [ -x "$p" ] && exec "$p" mcp ;; esac
done
for p in /opt/homebrew/bin/supermanctl /usr/local/bin/supermanctl /usr/bin/supermanctl "$HOME/.local/bin/supermanctl"; do
	[ -x "$p" ] && exec "$p" mcp
done
echo "Superman is not installed. Get it from https://github.com/saturn-ai-666/saturn-superman/releases/latest" >&2
exit 1
`

// manifest is the bundle's manifest.json.
func manifest(o BundleOptions) object {
	m := object{
		{"manifest_version", "0.3"},
		{"name", "superman"},
		{"display_name", "Superman"},
		{"version", o.Version},
		{"description", "Let Claude use your iPhone or Android phone, with you watching and approving the risky steps."},
		{"long_description", "Superman lets Claude operate your real iPhone or Android phone, while you watch on your computer, approve risky steps such as payments, take over and review what happened. " +
			"This extension starts the Superman app installed on your computer (https://github.com/saturn-ai-666/saturn-superman/releases/latest); install Superman first. " +
			"The first time Claude connects, Superman asks you to allow it."},
		{"author", object{{"name", "DIYgod"}, {"url", "https://github.com/DIYgod"}}},
		{"homepage", "https://github.com/saturn-ai-666/saturn-superman"},
		{"documentation", "https://github.com/saturn-ai-666/saturn-superman/blob/main/docs/mcp.md"},
		{"support", "https://github.com/saturn-ai-666/saturn-superman/issues"},
		{"repository", object{{"type", "git"}, {"url", "https://github.com/saturn-ai-666/saturn-superman"}}},
		{"license", "Apache-2.0"},
		{"icon", "icon.png"},
		{"server", object{
			{"type", "binary"},
			{"entry_point", "server/superman.sh"},
			{"mcp_config", mcpConfig(o)},
		}},
	}
	if o.Command == "" {
		// The release's bundle: the person may point it at Superman elsewhere.
		m = append(m, field{"user_config", object{
			{"superman", object{
				{"type", "file"},
				{"title", "Superman"},
				{"description", "Only when Superman is not in Applications: Superman's program, Superman.app/Contents/MacOS/Superman."},
				{"required", false},
			}},
		}})
	}
	return append(m,
		field{"tools", o.Tools},
		field{"keywords", []string{"phone", "android", "iphone", "mobile", "automation"}},
		field{"compatibility", object{{"platforms", platforms(o)}}},
	)
}

// mcpConfig is how Claude Desktop starts the bundle's server.
func mcpConfig(o BundleOptions) object {
	launch := object{{"command", "/bin/sh"}, {"args", []string{"${__dirname}/server/superman.sh"}}}
	switch {
	case o.Command == "":
		return append(launch,
			field{"env", object{{"SUPERMAN", "${user_config.superman}"}}},
			field{"platform_overrides", object{
				{"win32", object{{"command", `${HOME}\AppData\Local\Programs\Superman\Superman.exe`}, {"args", []string{"mcp"}}}},
			}})
	case o.GOOS == "windows":
		return object{{"command", o.Command}, {"args", []string{"mcp"}}}
	}
	return append(launch, field{"env", object{{"SUPERMAN", o.Command}}})
}

// platforms are the systems a bundle runs on, as MCPB names them.
func platforms(o BundleOptions) []string {
	switch {
	case o.Command == "":
		return []string{"darwin", "win32"}
	case o.GOOS == "windows":
		return []string{"win32"}
	case o.GOOS == "linux":
		return []string{"linux"}
	}
	return []string{"darwin"}
}

// WriteBundle writes Superman's MCP bundle for Claude Desktop.
func WriteBundle(w io.Writer, o BundleOptions) error {
	compact, err := marshal(manifest(o))
	if err != nil {
		return err
	}
	var m bytes.Buffer
	if err := json.Indent(&m, compact, "", "  "); err != nil {
		return err
	}
	z := zip.NewWriter(w)
	// A fixed time keeps the same bundle byte for byte.
	mod := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, f := range []struct {
		name string
		data []byte
		mode fs.FileMode
	}{
		{"manifest.json", append(m.Bytes(), '\n'), 0o644},
		{"icon.png", o.Icon, 0o644},
		{"server/superman.sh", []byte(launcher), 0o755},
	} {
		h := &zip.FileHeader{Name: f.name, Method: zip.Deflate, Modified: mod}
		h.SetMode(f.mode)
		fw, err := z.CreateHeader(h)
		if err != nil {
			return err
		}
		if _, err := fw.Write(f.data); err != nil {
			return err
		}
	}
	return z.Close()
}

// bundleApp is an app that installs MCP bundles: Claude Desktop.
type bundleApp struct {
	macID string // its bundle id, which macOS opens the bundle with
	// winName is a word of the app's name, program or app id on Windows
	// (in any case), by which Superman tells that Windows opens bundles with
	// it.
	winName string
}

// opensOnWindows reports whether Windows opens .mcpb files with the app:
// whether one of the names Windows gives the app it opens them with
// mentions it. Any other answer, such as no app, Windows' Open with dialog
// or Notepad, is not the app, as rundll32 would open the bundle there, or
// nowhere, and still report no error. A path's part in the home folder
// does not count: C:\Users\Claude holds the person's name.
func (app *bundleApp) opensOnWindows(e *Env) bool {
	if e.OpensWith == nil || app.winName == "" {
		return false
	}
	o := e.OpensWith(".mcpb")
	word := strings.ToLower(app.winName)
	for _, name := range []string{o.Name, o.Program, o.AppID} {
		if strings.Contains(strings.ToLower(belowHome(e.Home, name)), word) {
			return true
		}
	}
	return false
}

// belowHome is path without the home folder it starts with, if it does:
// C:\Users\Claude\AppData\Local\… is AppData\Local\…. Windows' paths
// ignore case, and either slash parts them.
func belowHome(home, path string) string {
	home = strings.TrimRight(home, `\/`)
	if home == "" || len(path) <= len(home) || !strings.EqualFold(path[:len(home)], home) {
		return path
	}
	if c := path[len(home)]; c != '\\' && c != '/' {
		return path
	}
	return path[len(home)+1:]
}

// openBundle writes Superman's MCP bundle for this computer, which starts
// this Superman, into Superman's folder, and opens it in the app, which asks the
// person to install it. On Windows it opens the bundle only when Windows
// opens .mcpb files with the app, which Claude Desktop from the Microsoft
// Store doesn't register for: then it reports byHand, and no error, for
// the person to drag the bundle into the app.
func (s *Setup) openBundle(ctx context.Context, app *bundleApp) (path string, byHand bool, err error) {
	if s.Dir == "" {
		return "", false, errors.New("Superman has no folder for its extension")
	}
	o := s.Bundle
	o.Command, o.GOOS = s.Server.Command, s.Env.GOOS
	if o.Version == "" {
		o.Version = "0.0.0"
	}
	var b bytes.Buffer
	if err := WriteBundle(&b, o); err != nil {
		return "", false, err
	}
	path = filepath.Join(s.Dir, "Superman.mcpb")
	if err := writeFile(path, b.Bytes()); err != nil {
		return "", false, err
	}
	name, args := "xdg-open", []string{path}
	switch s.Env.GOOS {
	case "darwin":
		name, args = "/usr/bin/open", []string{"-b", app.macID, path}
	case "windows":
		if !app.opensOnWindows(s.Env) {
			return path, true, nil
		}
		name, args = "rundll32.exe", []string{"url.dll,FileProtocolHandler", path}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if out, err := s.Env.Run(ctx, name, args...); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return path, false, fmt.Errorf("Superman could not open its extension in the app (%s); drag %s into the app's Settings › Extensions", msg, path)
	}
	return path, false, nil
}
