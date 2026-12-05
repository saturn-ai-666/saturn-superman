// Command superman is the Superman gateway, desktop app and MCP shim in one
// binary.
//
//	superman            desktop app (gateway + client)
//	superman daemon     gateway only, no UI
//	superman mcp        stdio MCP server for agents; forwards to the gateway
//	superman devices    list connected phones
//	superman helper     install the WebDriverAgent helper on an iPhone
//	superman token      print the agent token, for agents that connect over HTTP
//	superman quit       quit the running Superman
//	superman update     install a newer version of Superman
//	superman version    print the version
//
// Add --fake to daemon, mcp or devices to use scripted fake phones instead
// of real ones.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/saturn-ai-666/saturn-superman/internal/api"
	"github.com/saturn-ai-666/saturn-superman/internal/driver/ios"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "0.0.0-dev"

// iphoneKitSHA256 is the SHA-256 of this release's iPhone app kit, set at
// build time like version (scripts/dist.sh darwin, IPHONE_KIT).
var iphoneKitSHA256 = ""

func main() {
	ios.SupermanVersion = version // the iPhone app kit of this release
	ios.SupermanKitSHA256 = iphoneKitSHA256
	cmd, args := commandOf(os.Args[1:])
	err := dispatch(cmd, args)
	if err == nil {
		return
	}
	switch {
	case errors.Is(err, errUnknownCommand):
		usage()
	case errors.Is(err, flag.ErrHelp):
		// The command printed its usage because the command line asked
		// for it (-h, --help, help).
	default:
		var ee *exitError
		if errors.As(err, &ee) {
			// A usage error that printed itself (taskUsageError) has
			// nothing left to say.
			if ee.err != nil {
				fmt.Fprintf(os.Stderr, "superman %s: %v\n", cmd, ee.err)
			}
		} else {
			fmt.Fprintf(os.Stderr, "superman %s: %v\n", cmd, err)
		}
	}
	os.Exit(exitCode(err))
}

// exitCode is how a command ends: 0 when it did what it was asked,
// which includes printing its usage because the command line asked for
// help, as the commands spelled as a flag (-h, --help, help) do; 2 for a
// command Superman does not know, and for a usage error that ends through
// exitError; 1 for another failure.
func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exitError
	if errors.As(err, &ee) {
		return ee.code
	}
	switch {
	case errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUnknownCommand):
		return 2
	}
	return 1
}

// wordsUsageError refuses a word fs left, for a command that takes flags
// alone, with the exit status of a usage error, 2. flag.Parse stops at the
// first word that is not a flag, so a word where a flag was meant also
// drops the flags after it: `superman update now --check` would install the
// update it was asked only to look for. As `superman devices` refuses one.
func wordsUsageError(fs *flag.FlagSet) error {
	if fs.NArg() == 0 {
		return nil
	}
	fmt.Fprintf(fs.Output(), "%s: unexpected %q: it takes no arguments, only flags\n\n", fs.Name(), fs.Arg(0))
	fs.Usage()
	return &exitError{code: 2}
}

// errUnknownCommand says the command line named a command Superman does not
// know: main prints the usage and quits 2.
var errUnknownCommand = errors.New("unknown command")

// dispatch runs the command the command line names, with its flags.
func dispatch(cmd string, args []string) error {
	switch cmd {
	case "version", "--version", "-v":
		fmt.Println("superman", version)
		return nil
	case "help", "--help", "-h", "-help":
		usage()
		return nil
	case "app":
		return runApp(args)
	case "daemon":
		return runDaemon(args)
	case "mcp":
		return runMCP(args)
	case "devices":
		return runDevices(args)
	case "task":
		return runTask(args)
	case "companion":
		return runCompanion(args)
	case "helper":
		return runHelper(args)
	case "needs":
		return runNeeds(args)
	case "decide":
		return runDecide(args)
	case "token":
		return runToken(args)
	case "quit":
		return runQuit(args)
	case "update":
		return runUpdate(args)
	case "update-helper":
		// Not for people: the app starts it from a copy of itself to
		// install an update on Windows.
		return runUpdateHelper(args)
	}
	return errUnknownCommand
}

// commandOf splits the command line into the command and its flags. The
// first argument names the command unless it is a flag, which belongs to
// the app; the commands spelled as one (--version, -help) are the
// exception.
func commandOf(args []string) (cmd string, rest []string) {
	if len(args) > 0 && (!strings.HasPrefix(args[0], "-") || isCommandFlag(args[0])) {
		return args[0], args[1:]
	}
	return "app", args
}

// isCommandFlag reports whether a first argument that looks like a flag is
// really a command, such as --version. dispatch has a case for every one
// of them; one it lacks would print the usage and quit 2, as an unknown
// command does.
func isCommandFlag(arg string) bool {
	switch arg {
	case "--version", "-v", "help", "--help", "-h", "-help":
		return true
	}
	return false
}

func usage() {
	fmt.Fprint(os.Stderr, `Usage: supermanctl [command] [flags]

supermanctl is the command that Homebrew's cask and the Linux packages
install; Superman's own executable takes the same commands.

Commands:
  (none)    start the desktop app (gateway and window); same as "app"
  daemon    run the gateway without UI
  mcp       run the MCP server on stdio (agents launch this); starts the
            gateway when none is running, unless you quit Superman
  devices   list connected phones
  task run|status|steer|cancel|list
            hand Ask Superman a task from a shell and follow it, as an agent
            named "Superman CLI" or -as name ("supermanctl task help")
  companion install [phone]
            install or update Superman on the phone, Superman's app for Android phones
  helper install [--team ID] [--bundle-id ID] [--local-signing]
                 [--helper-only] [phone]
            build Superman on the iPhone, Superman's app for the iPhone, with
            WebDriverAgent in it, with Xcode and install it on the phone
            (--helper-only: the older Superman Helper); run it again when its
            signature runs out (macOS)
  token     print the agent token, which agents connecting over HTTP send
  quit      quit the running Superman (the app or the daemon); agents do not
            start it again until you open it
  update [--check]
            say whether a newer Superman is out and install it (while Superman
            is not running; the app updates itself)
  version   print the version

Flags:
  --fake    use scripted fake phones (app, daemon, mcp, devices)
  --http addr
            daemon: also serve MCP over HTTP at addr (127.0.0.1:7465)

Environment:
  SUPERMAN_HOME         keep config, data and the socket under this folder
  SUPERMAN_UPDATE_FEED  read updates from this feed (latest.json) instead
`)
}

// quitUsage is what `superman quit -h` prints, and what a word the command
// does not take ends with.
const quitUsage = `Usage: supermanctl quit

Asks the running Superman, the app's or the daemon's, to quit, and waits until
its socket goes away. Agents do not start it again until you open it.
`

// tokenUsage is what `superman token -h` prints, and what a word the command
// does not take ends with.
const tokenUsage = `Usage: supermanctl token

Prints the agent token, which agents that connect over HTTP send as a bearer
token, and makes one when there is none yet.
`

// noArgsUsageError refuses a word fs left, for a command that takes no
// words and no flags, with the exit status of a usage error, 2, as
// `superman devices` refuses one.
func noArgsUsageError(fs *flag.FlagSet) error {
	if fs.NArg() == 0 {
		return nil
	}
	fmt.Fprintf(fs.Output(), "%s: unexpected %q: it takes nothing, no words and no flags\n\n", fs.Name(), fs.Arg(0))
	fs.Usage()
	return &exitError{code: 2}
}

// runQuit asks the running gateway, the app's or the daemon's, to quit, and
// waits until its socket goes away.
func runQuit(args []string) error {
	fs := flag.NewFlagSet("superman quit", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(fs.Output(), quitUsage) }
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		// The flag package said why, once, with the usage above; main
		// printing it again would say it twice. A bad flag is a usage
		// error, as in `superman devices`: 2.
		return &exitError{code: 2}
	}
	if err := noArgsUsageError(fs); err != nil {
		return err
	}
	dirs, err := api.DefaultDirs()
	if err != nil {
		return err
	}
	ctl, err := api.DialControl(dirs)
	if err != nil {
		fmt.Println("Superman is not running.")
		return nil
	}
	err = ctl.Call("quit", nil, nil)
	ctl.Close()
	if err != nil {
		return err
	}
	// Quit on purpose: agents do not start it again until it is opened
	// (quitmark.go). The app notes it too; a daemon does not.
	if err := markQuit(dirs); err != nil {
		fmt.Fprintf(os.Stderr, "superman quit: %v\n", err)
	}
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		c, err := api.DialControl(dirs)
		if err != nil {
			return nil
		}
		c.Close()
	}
	return errors.New("Superman is still running after 15 s")
}

// runToken prints the agent token, creating it when missing. Agents that
// connect over HTTP send it as a bearer token; `superman mcp` reads it itself.
func runToken(args []string) error {
	fs := flag.NewFlagSet("superman token", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(fs.Output(), tokenUsage) }
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		// Said once, with the usage above: a bad flag is a usage error,
		// 2, as in `superman devices`.
		return &exitError{code: 2}
	}
	if err := noArgsUsageError(fs); err != nil {
		return err
	}
	dirs, err := api.DefaultDirs()
	if err != nil {
		return err
	}
	if err := dirs.Ensure(); err != nil {
		return err
	}
	tok, err := api.EnsureToken(dirs.TokenFile())
	if err != nil {
		return err
	}
	fmt.Println(tok)
	return nil
}
