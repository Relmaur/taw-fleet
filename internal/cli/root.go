// Package cli holds the taw-fleet commands.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	osexec "os/exec"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/Relmaur/taw-fleet/internal/actions"
	"github.com/Relmaur/taw-fleet/internal/agent"
	"github.com/Relmaur/taw-fleet/internal/bugsmash"
	"github.com/Relmaur/taw-fleet/internal/config"
	"github.com/Relmaur/taw-fleet/internal/doctor"
	"github.com/Relmaur/taw-fleet/internal/exec"
	"github.com/Relmaur/taw-fleet/internal/github"
	"github.com/Relmaur/taw-fleet/internal/herdr"
	"github.com/Relmaur/taw-fleet/internal/live"
	"github.com/Relmaur/taw-fleet/internal/local"
	"github.com/Relmaur/taw-fleet/internal/notes"
	"github.com/Relmaur/taw-fleet/internal/pagespeed"
	"github.com/Relmaur/taw-fleet/internal/paths"
	"github.com/Relmaur/taw-fleet/internal/scan"
	"github.com/Relmaur/taw-fleet/internal/selfupdate"
	"github.com/Relmaur/taw-fleet/internal/site"
	"github.com/Relmaur/taw-fleet/internal/style"
	"github.com/Relmaur/taw-fleet/internal/tui"
	"github.com/Relmaur/taw-fleet/internal/wpremote"
)

// BuildInfo is what the release build stamps into the binary.
type BuildInfo struct {
	Version string
	Commit  string
}

// Deps is everything the commands touch outside the process. Tests build
// their own; Execute builds the real ones.
type Deps struct {
	Paths  paths.Paths
	Runner exec.Runner
	In     io.Reader // answers to y/N questions; wp's stdin
	Out    io.Writer
	Err    io.Writer
	Dark   bool           // the terminal has a dark background
	GitHub *github.Client // newest-release lookups; nil = built from Paths

	Updater    *selfupdate.Updater                             // self-update; nil = the real one
	Executable func() (string, error)                          // the running binary; nil = os.Executable
	Live       func(context.Context) (*live.Prober, error)     // production checks; nil = Keychain key + pinned keys
	Feedback   func(context.Context) (*bugsmash.Prober, error) // BugSmash comments; nil = the Keychain's API key
	WPHTTP     *http.Client                                    // wp-remote's HTTP client; nil = the real one
	WebHTTP    *http.Client                                    // production's public pages (launch-report); nil = the real one
	// PageSpeed measures a page for the monthly report; nil = Google's API.
	PageSpeed func(ctx context.Context, url, strategy string) (pagespeed.Result, error)

	// Confirm answers the y/N questions instead of the terminal, when set:
	// the MCP server captures the question and declines it.
	Confirm func(question string) (bool, error)

	// Interactive is true when stdin and stdout are a terminal: only then
	// does `taw-fleet` alone open the dashboard, and only then are y/N
	// questions asked.
	Interactive bool

	active *scan.ActiveTheme // shared by every scan of this process (cache)
}

// palette is the look: the terminal's background, and the config's icons.
func (d Deps) palette() style.Palette {
	p := style.New(d.Dark)
	if cfg, err := config.Load(d.Paths); err == nil {
		p = p.WithIcons(cfg.Icons)
	}
	return p
}

// globals are the flags every command shares.
type globals struct {
	offline  bool
	window   bool
	inWindow bool   // started by openWindow: draw inline, the window is ours
	site     string // open the dashboard on this site (a notification's click)
	atLogin  bool   // the login agent's run: a window, if open_at_login still says so
}

func (d Deps) github(g *globals) *github.Client {
	c := d.GitHub
	if c == nil {
		c = github.New(d.Paths.CacheDir, github.TokenSource(d.Paths, d.Runner))
	}
	c.Offline = g.offline
	return c
}

// accounts marks themes of other GitHub accounts, from the config.
func (d Deps) accounts() scan.Accounts {
	cfg, _ := config.Load(d.Paths)
	a := scan.Accounts{Mine: cfg.GitHubOwners, Sites: map[string]string{}}
	for slug, s := range cfg.Sites {
		if s.GitHubAccount != "" {
			a.Sites[slug] = s.GitHubAccount
		}
	}
	return a
}

// tags puts each site's tags (and moved_to) from the settings on the scanned
// sites, read fresh on every scan (a tag set from the dashboard or the CLI
// shows at once).
func (d Deps) tags(sites []site.Site) {
	cfg, err := config.Load(d.Paths)
	if err != nil {
		return
	}
	for i := range sites {
		c := cfg.Sites[sites[i].Slug]
		sites[i].Tags = c.Tags
		sites[i].Moved = nil
		if c.Moved() {
			sites[i].Moved = &site.Moved{To: c.MovedTo, URL: c.MovedURL}
		}
	}
}

func (d Deps) scanner(g *globals) *scan.Scanner {
	src := scan.NewLocalSource(d.Paths)
	src.Live = func(ctx context.Context) (map[string]site.Status, error) {
		gql, err := local.NewGraphQL(d.Paths)
		if err != nil {
			return nil, err
		}
		return gql.Statuses(ctx)
	}
	sc := &scan.Scanner{
		Sources:   []scan.Source{src},
		Enrichers: []scan.Enricher{scan.GitEnricher{Runner: d.Runner}, scan.CoreEnricher{}, scan.DriftEnricher{CacheDir: d.Paths.CacheDir}, scan.DevEnricher{}},
		Lookups:   []scan.Lookup{scan.GitHubLookup{Client: d.github(g)}},
		After:     []func([]site.Site){d.accounts().Apply, d.tags},
	}
	if d.active != nil {
		sc.Sites = []scan.SiteEnricher{d.active}
	}
	return sc
}

func (d Deps) doctorOptions() doctor.Options {
	return doctor.Options{PHPAvailable: func(v string) bool {
		_, ok := local.PHPBinary(d.Paths, v)
		return ok
	}}
}

// coreLatest asks GitHub for the newest taw-core now, not from the
// hour-long cache (an update-all right after a release must see it).
func (d Deps) coreLatest(g *globals) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		c := d.github(g)
		c.TTL = time.Second
		l, err := c.LatestTag(ctx, "Relmaur", "taw-core")
		return l.Tag, err
	}
}

// openWindow opens the dashboard in a new terminal window, unless
// --window=false or the config's window = false says not to. The new window
// runs with --window=false. When no window opens, it says why and the
// dashboard opens here instead.
//
// force opens one whatever the settings say: there's no terminal to draw in
// (a notification's click).
func (d Deps) openWindow(cmd *cobra.Command, g *globals, force bool) bool {
	a, err := d.actions()
	if err != nil {
		if force {
			_, _ = fmt.Fprintf(d.Err, "Couldn't open a new window (%v).\n", err)
		}
		return false // the dashboard reports a broken config
	}
	want := a.Config.OpensWindow()
	if cmd.Flags().Changed("window") {
		want = g.window
	}
	if !want && !force {
		return false
	}
	exe := d.Executable
	if exe == nil {
		exe = os.Executable
	}
	path, err := exe()
	if err == nil {
		args := append(d.Paths.Args(), "--window=false", "--in-window")
		if g.offline {
			args = append(args, "--offline")
		}
		if g.site != "" {
			args = append(args, "--site", g.site)
		}
		var term string
		if term, err = a.Window(cmd.Context(), path, args); err == nil {
			_, _ = fmt.Fprintf(d.Out, "Opened the dashboard in a new %s window.\n", term)
			return true
		}
	}
	_, _ = fmt.Fprintf(d.Err, "Couldn't open a new window (%v); opening the dashboard here.\n", err)
	return false
}

// showInHerdr opens the site in the Herdr Integration (in the fleet's
// herdr_space, else the shown space), when Herdr runs and has the mod.
func (d Deps) showInHerdr(cmd *cobra.Command, g *globals) bool {
	c := herdr.Client{Paths: d.Paths, Exec: d.Runner}
	if !c.Running(cmd.Context()) {
		return false
	}
	key := d.Paths.Fleet.Name
	if d.Paths.Fleet.Default {
		key = "default" // the mod's key for the default fleet
	}
	if err := c.ShowSite(cmd.Context(), key, g.site, d.Paths.Fleet.HerdrSpace); err != nil {
		_, _ = fmt.Fprintf(d.Err, "Couldn't open it in Herdr (%v); opening a window.\n", err)
		return false
	}
	_, _ = fmt.Fprintf(d.Out, "Opened %s in Herdr's TAW Fleet.\n", g.site)
	return true
}

// AppEnv is set to "1" by TAW Fleet.app's Info.plist (LSEnvironment), which
// macOS applies only when it opens the app: Finder, Spotlight, `open`. The
// launchd agents run the same binary without it (docs/signing.md).
const AppEnv = "TAW_FLEET_APP"

// NewRoot builds the command tree.
func NewRoot(info BuildInfo, d Deps) *cobra.Command {
	d.active = &scan.ActiveTheme{Paths: d.Paths, Runner: d.Runner}
	root := &cobra.Command{
		Use:           "taw-fleet",
		Short:         "The TAW sites on this Mac: status, versions and shortcuts",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	g := &globals{}
	// No subcommand: the dashboard in a terminal, the list table otherwise
	// (piped, redirected, CI).
	root.Args = cobra.NoArgs
	root.RunE = func(cmd *cobra.Command, _ []string) error {
		if g.atLogin {
			return d.atLogin(cmd, g)
		}
		if !d.Interactive {
			// A notification's click, or TAW Fleet.app opened from Finder or Spotlight
			// (its Info.plist sets AppEnv): no terminal here.
			if g.site != "" || d.Paths.Getenv(AppEnv) == "1" {
				// A click with Herdr running opens the site in the Herdr Integration.
				if g.site != "" && d.showInHerdr(cmd, g) {
					return nil
				}
				if d.openWindow(cmd, g, true) {
					return nil
				}
				return errors.New("couldn't open the dashboard in a new window")
			}
			return runList(cmd, d, g, false, false, nil)
		}
		if d.openWindow(cmd, g, false) {
			return nil
		}
		deps := tui.Deps{
			Scan:      d.scanner(g).Run,
			ScanFresh: d.freshScanner(g).Run,
			Doctor:    func(rep scan.Report) []site.Finding { return doctor.Run(rep, d.doctorOptions()) },
			Paths:     d.Paths,
			Version:   info.Version,
			Dark:      d.Dark,
			Icons:     d.iconSet(),
			Refresh:   time.Minute,
			Inline:    g.inWindow,
			Select:    g.site,
		}
		deps.SiteOp = d.runSiteOp
		deps.EndLeftovers = func(ctx context.Context, l local.Leftovers) (local.Leftovers, error) {
			return local.EndLeftovers(ctx, d.Runner, l)
		}
		if !g.offline {
			gh := d.github(g)
			deps.GitHub = gh.Repos
		}
		if cfg, err := config.Load(d.Paths); err == nil && len(liveTargets(cfg)) > 0 {
			targets := liveTargets(cfg)
			deps.Production = map[string]bool{}
			for _, t := range targets {
				deps.Production[t.Slug] = true
			}
			deps.Live = func(ctx context.Context, fresh bool) (map[string]site.Production, error) {
				pr, err := d.prober(ctx)
				if err != nil {
					return nil, err
				}
				return pr.ProbeAll(ctx, targets, fresh), nil
			}
		}
		if cfg, err := config.Load(d.Paths); err == nil && len(feedbackTargets(cfg)) > 0 {
			deps.Feedback = func(ctx context.Context, fresh bool) (map[string]site.Feedback, error) {
				return d.checkFeedback(ctx, feedbackTargets(cfg), fresh)
			}
		}
		deps.ReportDir = d.reportDir()
		deps.Notes = func(slug string) ([]notes.Entry, error) { return notes.Read(d.notesFile(slug)) }
		deps.AddNote = func(slug, text string) error {
			return notes.Add(d.notesFile(slug), slug, notes.Entry{At: time.Now(), By: notes.You, Text: text})
		}
		deps.ReportTask = func(s site.Site, month string) actions.Task {
			return d.reportTask(g, s, month)
		}
		deps.LaunchTask = func(s site.Site, theme string) actions.Task {
			return d.launchTask(g, s, theme)
		}
		// A broken config only disables the shortcuts; the dashboard still opens.
		if a, err := d.actions(); err != nil {
			deps.ActionsErr = err
		} else {
			a.CoreLatest = d.coreLatest(g)
			if g.offline {
				a.World = nil // U only updates
			}
			deps.Actions = a
			deps.CreateDefaults = a.Config.Create
			deps.TTY = a.TTY(cmd.Context())
			cfg := a.Config
			deps.Settings = cfg.Site
			deps.GroupBy = cfg.GroupBy
			deps.SaveTags = func(slug string, tags []string) error {
				_, err := config.SetSiteList(d.Paths, slug, "tags", tags)
				return err
			}
			deps.SaveGroupBy = func(g string) error {
				_, err := config.SetTop(d.Paths, "group_by", g)
				return err
			}
			deps.HasBot = wpremote.Store{Exec: d.Runner}.Has
			d.syncLogin(cmd, cfg)
			deps.OpenAtLogin = cfg.OpenAtLogin
			deps.SaveOpenAtLogin = func(on bool) error { return d.setOpenAtLogin(cmd, on) }
			if exe, err := d.exePath(); err == nil {
				// The terminal goes to the wizard while the dashboard waits (tea.ExecProcess
				// needs an *exec.Cmd: the one place the dashboard starts a process itself).
				ctx := cmd.Context()
				deps.DeploySetup = func(slug, theme string) *osexec.Cmd {
					return osexec.CommandContext(ctx, exe, append(d.Paths.Args(), "deploy", "setup", slug, "--theme", theme)...) //nolint:gosec // taw-fleet itself
				}
			}
			if claude, err := a.Claude(); err == nil {
				deps.Chat, deps.ChatWrites = d.chatter(claude), chatWrites()
				if a.Herdr != nil && a.Herdr.Inside() {
					// Inside Herdr, > opens Claude Code in its own tab: in the
					// fleet folder, or the theme's folder for a site.
					deps.ChatTab = func(ctx context.Context, sc agent.Scope) (string, error) {
						dir := sc.Path
						if dir == "" {
							dir = d.Paths.FleetDir
							if err := os.MkdirAll(dir, 0o755); err != nil {
								return "", err
							}
						}
						return a.ChatTab(ctx, dir, sc.Site)
					}
				}
				// The fleet folder stays current (after an upgrade, a settings change).
				if f, _, err := d.writeFleet(info.Version); err == nil {
					deps.FleetSkills = fleetSkills(f.Dir)
				}
			}
		}
		return tui.Run(cmd.Context(), deps)
	}
	root.Flags().BoolVar(&g.window, "window", true, "open the dashboard in a new terminal window (config: window)")
	root.Flags().BoolVar(&g.inWindow, "in-window", false, "")
	_ = root.Flags().MarkHidden("in-window")
	root.Flags().BoolVar(&g.atLogin, "at-login", false, "")
	_ = root.Flags().MarkHidden("at-login")
	root.Flags().StringVar(&g.site, "site", "", "open the dashboard on this site, its details showing")
	root.PersistentFlags().BoolVar(&g.offline, "offline", false, "use the cache: don't ask GitHub for the newest versions, nor production (live) or BugSmash (comments)")
	addFleetFlags(root)
	root.SetOut(d.Out)
	root.SetErr(d.Err)
	root.AddCommand(newVersionCmd(info), newListCmd(d, g), newTagCmd(d, g), newMovedCmd(d, g), newNotesCmd(d, g), newShowCmd(d, g), newDoctorCmd(d, g),
		newOpenCmd(d, g), newHandoffCmd(d, g), newSkillsCmd(d, g), newConfigCmd(d),
		newSiteOpCmd(d, g, local.Start), newSiteOpCmd(d, g, local.Stop), newSiteOpCmd(d, g, local.Restart), newUnstickCmd(d, g), newWPRemoteCmd(d, g),
		newWPCmd(d, g), newSyncCmd(d, g), newUpdateCmd(d, g), newInspectCmd(d, g),
		newSelfUpdateCmd(info, d), newCreateCmd(d), newLiveCmd(d, g), newWorkCmd(d, g), newPRsCmd(d, g), newMergeCmd(d, g), newRolloutCmd(d, g), newPurgeCmd(d, g), newPullCmd(d, g), newRefreshCmd(d, g), newCommentsCmd(d, g), newBranchCmd(d, g), newMCPCmd(info, d), newWatchCmd(d, g), newRestoreCmd(d, g), newReportCmd(d, g), newChatCmd(d, g), newInitCmd(info, d), newReadyCmd(d, g), newRepoCmd(d, g), newDeployCmd(d, g), newLaunchReportCmd(d, g), newPublishCmd(d, g), newFleetsCmd(d), newHerdrCmd(info, d))
	return root
}

func newVersionCmd(info BuildInfo) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the taw-fleet version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "taw-fleet %s (%s)\n", info.Version, info.Commit)
			return err
		},
	}
}

// Execute runs the CLI and returns the process exit code.
func Execute(info BuildInfo) int {
	p, err := paths.Default()
	if err == nil {
		cwd, _ := os.Getwd()
		p, err = SelectFleet(p, os.Args[1:], cwd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "taw-fleet:", err)
		return 1
	}
	// Every taw-fleet this one starts (a terminal, Claude's MCP server, a
	// helper) works on the same fleet.
	for _, kv := range p.Env() {
		k, v, _ := strings.Cut(kv, "=")
		_ = os.Setenv(k, v)
	}
	dark := style.IsDark(os.Getenv)
	d := Deps{
		Paths: p, Runner: exec.OSRunner{}, In: os.Stdin, Out: os.Stdout, Err: os.Stderr, Dark: dark,
		Interactive: term.IsTerminal(os.Stdout.Fd()) && term.IsTerminal(os.Stdin.Fd()),
	}
	if err := NewRoot(info, d).Execute(); err != nil {
		var code exitCode
		if errors.As(err, &code) {
			return int(code)
		}
		pal := style.New(dark)
		_, _ = lipgloss.Fprintln(os.Stderr, pal.Fg(pal.Err).Render("taw-fleet:"), err)
		return 1
	}
	return 0
}

// iconSet is the config's "icons" ("" when there's no config).
func (d Deps) iconSet() string {
	if cfg, err := config.Load(d.Paths); err == nil {
		return cfg.Icons
	}
	return ""
}
