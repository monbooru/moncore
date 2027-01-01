// Package app starts an app with a web page: its command line, its settings,
// its log file and tray on a desktop, its server, and its stop.
package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/monbooru/moncore/app/config"
	"github.com/monbooru/moncore/desktop"
	"github.com/monbooru/moncore/logx"
	"golang.org/x/crypto/bcrypt"
)

// Build is what a build stamps into the binary.
type Build struct {
	Version string
	// Package names the artifact kind: docker, flatpak, ...; "source" or
	// "" for a build from the tree.
	Package string
	// Variant names a build of one package for other hardware, "" for the
	// plain one.
	Variant string
}

// Label names the artifact and its variant, "" for a build from the tree.
func (b Build) Label() string {
	parts := make([]string, 0, 2)
	if b.Package != "" && b.Package != "source" {
		parts = append(parts, b.Package)
	}
	if b.Variant != "" {
		parts = append(parts, b.Variant)
	}
	return strings.Join(parts, ", ")
}

// Line is what -version prints.
func (b Build) Line(name string) string {
	line := name + " " + b.Version
	if label := b.Label(); label != "" {
		line += " (" + label + ")"
	}
	return line
}

// Command is a word of the command line run instead of the server.
type Command struct {
	Name  string
	Usage string
	Help  string
	Run   func(args []string) int
}

// Start is what the command line and the profile settled before the
// settings load.
type Start struct {
	Build      Build
	ConfigPath string
	Desktop    bool
	NoBrowser  bool
	// Layout holds the folders of the desktop profile.
	Layout    desktop.Layout
	Container bool
	// Fresh is a start with no settings file yet.
	Fresh bool
}

type Server interface {
	Handler() http.Handler
	QuitRequested() <-chan struct{}
	RequestQuit()
	RestartRequested() bool
	TrayEnabled() bool
	DesktopHook() desktop.Hook
}

type Running struct {
	Server Server
	// HTTP adjusts the server before it serves.
	HTTP func(*http.Server)
	// Note follows the address on the listening line.
	Note     string
	Serving  func()
	Stopping func()
	Close    func()
}

type App[C any] struct {
	Name           string
	Build          Build
	DefaultDesktop bool
	// Port is the one the health check knocks on when nothing names one.
	Port     string
	Commands []Command
	Settings *config.Loader[C]
	// DesktopSeed and HostSeed fill a new settings file, on a desktop and
	// outside a container.
	DesktopSeed func(desktop.Layout) func(*C)
	HostSeed    func(configPath string) func(*C)
	// Before runs ahead of the settings, Loaded once they are read.
	Before       func(st *Start) error
	Loaded       func(st *Start, c *C)
	ListenFailed func(st *Start)
	// Serve gets the running settings, saved where they were loaded from.
	Serve func(st *Start, conf *config.Provider[C]) (*Running, error)
}

// A desktop's other instance may hold its answer back that long while it
// starts.
const bindWait = 45 * time.Second

// Cutting off a request mid-response would report a failure for work that
// landed.
const shutdownDrain = 10 * time.Second

// command runs the subcommand args start with, and returns when they start
// with none.
func (a *App[C]) command(args []string) {
	if len(args) == 0 {
		return
	}
	if args[0] == "healthcheck" {
		a.healthcheck(args[1:])
		os.Exit(0)
	}
	for _, c := range a.Commands {
		if args[0] == c.Name {
			os.Exit(c.Run(args[1:]))
		}
	}
}

// Run is main. It returns once the app stopped, or exits on a failure.
func Run[C any](a *App[C]) {
	// Before anything prints: a Windows GUI build starts with no console.
	desktop.AttachConsole()

	a.command(os.Args[1:])

	configPath := flag.String("config", "./"+a.Name+".toml", "path to "+a.Name+".toml config file")
	hashPassword := flag.String("hash-password", "", "print bcrypt hash of the given password and exit")
	desktopMode := flag.Bool("desktop", a.DefaultDesktop, "desktop profile: OS-native paths, a log file, a browser at startup")
	noBrowser := flag.Bool("no-browser", false, "with -desktop, do not open a browser at startup")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Usage = a.Usage
	flag.Parse()
	// The packages and the images put flags of their own before a command.
	a.command(flag.Args())
	if flag.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "%s: %q is not a command\n", a.Name, flag.Arg(0))
		os.Exit(2)
	}

	if *showVersion {
		fmt.Println(a.Build.Line(a.Name))
		return
	}
	if *hashPassword != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(*hashPassword), bcrypt.DefaultCost)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error hashing password: %v\n", err)
			os.Exit(1)
		}
		fmt.Println(string(hash))
		return
	}

	// Registered first so it runs last, once the other defers have
	// flushed and closed what the app holds.
	exitCode := 0
	defer func() {
		if exitCode != 0 {
			os.Exit(exitCode)
		}
	}()

	st := &Start{Build: a.Build, ConfigPath: *configPath, Desktop: *desktopMode, NoBrowser: *noBrowser, Container: InContainer(a.Name)}
	f := fatal{app: a.Name}
	// Runs after the defers below, so the new process finds the port, the
	// files and the log released.
	restartOnExit := false
	defer func() {
		if !restartOnExit {
			return
		}
		if err := desktop.Relaunch(); err != nil {
			if st.Layout.LogDir != "" {
				if lf, ferr := desktop.OpenLog(st.Layout.LogDir, a.Name); ferr == nil {
					defer func() { _ = lf.Close() }()
				}
			}
			f.report("restart: " + err.Error())
		}
	}()

	var seed func(*C)
	if st.Desktop {
		f.dialog = true
		layout, err := desktop.Resolve(a.Name, explicitFlag("config", *configPath))
		if err != nil {
			f.exit("resolving the desktop paths: %v", err)
		}
		st.Layout = layout
		st.ConfigPath = layout.ConfigPath
		// Before the settings load, so every fatal below reaches the file too.
		if lf, err := desktop.OpenLog(layout.LogDir, a.Name); err != nil {
			logx.Warnf("could not open a log file under %s: %v", layout.LogDir, err)
		} else {
			defer func() { _ = lf.Close() }()
		}
		if a.DesktopSeed != nil {
			seed = a.DesktopSeed(layout)
		}
	} else if !st.Container && a.HostSeed != nil {
		seed = a.HostSeed(st.ConfigPath)
	}
	if a.Before != nil {
		if err := a.Before(st); err != nil {
			f.exit("%v", err)
		}
	}

	_, statErr := os.Stat(st.ConfigPath)
	st.Fresh = os.IsNotExist(statErr)
	base := ""
	if st.Layout.Portable {
		base = st.Layout.ConfigDir
	}
	cfg, err := a.Settings.Load(st.ConfigPath, base, seed)
	if err != nil {
		f.exit("loading config: %v", err)
	}
	shared := a.Settings.Shared(cfg)
	logx.Set(shared.Log.Level)
	if a.Loaded != nil {
		a.Loaded(st, cfg)
	}
	bind := shared.Server.BindAddress

	var ln net.Listener
	if st.Desktop {
		ln, err = desktop.Listen(a.Name, bind, bindWait)
		if errors.Is(err, desktop.ErrRunning) {
			if err := desktop.HandOver(a.Name, bind, !st.NoBrowser); err != nil {
				logx.Warnf("%v", err)
			}
			return
		}
		if err != nil {
			f.exit("%v", err)
		}
	} else if ln, err = net.Listen("tcp", bind); err != nil {
		if a.ListenFailed != nil {
			a.ListenFailed(st)
		}
		f.exit("HTTP server: %v", err)
	}

	conf := a.Settings.Provider(cfg)
	conf.Persist(st.ConfigPath, base)
	run, err := a.Serve(st, conf)
	if err != nil {
		f.exit("%v", err)
	}
	srv := run.Server

	httpSrv := &http.Server{Addr: bind, Handler: srv.Handler()}
	if run.HTTP != nil {
		run.HTTP(httpSrv)
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	srvErr := make(chan error, 1)
	go func() {
		logx.Infof("%s listening on %s%s", a.Name, bind, run.Note)
		if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			srvErr <- err
		}
	}()
	if run.Serving != nil {
		run.Serving()
	}

	if st.Desktop {
		if !st.NoBrowser {
			go func() {
				if err := desktop.OpenWhenServing(a.Name, bind, 30*time.Second); err != nil {
					logx.Warnf("%v", err)
				}
			}()
		}
		if srv.TrayEnabled() {
			trayCtx, stopTray := context.WithCancel(context.Background())
			trayDone := make(chan struct{})
			// The icon stays on screen until the tray's own loop removes it.
			defer func() {
				stopTray()
				select {
				case <-trayDone:
				case <-time.After(time.Second):
				}
			}()
			go func() {
				defer close(trayDone)
				runTray(trayCtx, a.Name, srv, bind)
			}()
		}
	}

	select {
	case <-quit:
		logx.Infof("shutting down...")
	case <-srv.QuitRequested():
		logx.Infof("shutting down on request...")
	case err := <-srvErr:
		f.report("HTTP server: " + err.Error())
		exitCode = 1
	}
	signal.Stop(quit)
	_ = drain(httpSrv, run.Stopping, shutdownDrain)
	if run.Close != nil {
		run.Close()
	}
	restartOnExit = srv.RestartRequested()
}

func (a *App[C]) Usage() {
	out := flag.CommandLine.Output()
	lines := append(append([]Command(nil), a.Commands...), Command{Usage: "healthcheck [flags]", Help: "exit 0 when the local " + a.Name + " answers"})
	width := 0
	for _, c := range lines {
		width = max(width, len(c.Usage))
	}
	fmt.Fprintf(out, "usage: %s [flags]\n", a.Name)
	for _, c := range lines {
		fmt.Fprintf(out, "%s%s %-*s   %s\n", strings.Repeat(" ", len("usage:")+1), a.Name, width, c.Usage, c.Help)
	}
	fmt.Fprintln(out)
	flag.PrintDefaults()
}

// drain runs stopping, then lets the requests in flight finish, for at
// most timeout.
func drain(srv *http.Server, stopping func(), timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if stopping != nil {
		stopping()
	}
	return srv.Shutdown(ctx)
}

// InContainer is true in the app's image, which alone sets
// <APP>_CONTAINER.
func InContainer(name string) bool {
	return os.Getenv(strings.ToUpper(name)+"_CONTAINER") != ""
}

// A shortcut launch on Windows has no console, so a startup failure must
// reach a message box.
type fatal struct {
	app    string
	dialog bool
}

func (f fatal) report(msg string) {
	logx.Errorf("FATAL %s", msg)
	if f.dialog {
		desktop.ShowError(f.app, msg)
	}
}

// Only for failures early enough that no defer is owed anything.
func (f fatal) exit(format string, a ...any) {
	f.report(fmt.Sprintf(format, a...))
	os.Exit(1)
}

func explicitFlag(name, value string) string {
	passed := ""
	flag.Visit(func(f *flag.Flag) {
		if f.Name == name {
			passed = value
		}
	})
	return passed
}

func runTray(ctx context.Context, name string, srv Server, bindAddr string) {
	local := desktop.LoopbackAddr(bindAddr)
	hook := srv.DesktopHook()
	err := desktop.RunTray(ctx, desktop.TrayMenu{
		Title:    hook.Name,
		IconPath: desktop.TrayIcon(name),
		Open: func() {
			if err := desktop.OpenBrowser("http://" + local); err != nil {
				logx.Warnf("could not open a browser: %v", err)
			}
		},
		Quit:      srv.RequestQuit,
		Autostart: hook,
	})
	if err != nil {
		logx.Infof("tray: %v", err)
	}
}
