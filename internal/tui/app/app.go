// Package app provides a terminal application shell on top of Bubble Tea v2:
// chrome (header/footer), an overlay stack, keybindings mapped to named
// commands, and quit handling. It hosts a Content screen and routes input
// following the conventions shared by the shopware-cli TUIs: overlays capture
// input and close by returning nil plus an Emit(result) command; ctrl+c runs
// the quit command, which screens may override.
//
// The package is a trimmed copy of lattice's app shell
// (github.com/shyim/lattice/app) with theme, focus, jobs, toasts, and drawer
// support stripped — colors come from the flat internal/tui package instead.
package app

import (
	"os"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/shopware/shopware-cli/internal/tui"
)

// Options configure a new App shell.
type Options struct {
	// Content is the main screen (required for a useful app).
	Content Content
	// Header renders above the main content each frame (optional).
	Header func(ctx Context) string
	// Footer renders below the main content each frame (optional).
	Footer func(ctx Context) string
	// WindowTitle sets the terminal window title when non-empty.
	WindowTitle string
	// WindowTitleFunc overrides WindowTitle each frame when set.
	WindowTitleFunc func(ctx Context) string
	// QuitKeys binds extra keys to the quit command (ctrl+c is always bound
	// unless DisableDefaultKeys is set).
	QuitKeys []string
	// DisableDefaultKeys skips the default ctrl+c quit binding.
	DisableDefaultKeys bool
	// Bindings are extra key bindings.
	Bindings []Binding
	// FullscreenOverlay when true (default) replaces the entire view with the
	// top overlay. When false, the overlay replaces only the main region and
	// the header/footer chrome stays visible.
	FullscreenOverlay *bool
	// AltScreen enables the alternate screen buffer (default true).
	AltScreen *bool
	// Mouse enables cell-motion mouse when true.
	Mouse bool
	// MouseFunc overrides Mouse each frame when set, so content can release
	// the mouse on screens that have no use for it and leave text selection to
	// the terminal. While the mouse is captured, the shell selects and copies
	// text itself (see selection.go). Not part of lattice's shell.
	MouseFunc func() bool
	// OnExit runs once the program has ended, with the error Run returns. It
	// also runs when a signal or a recovered panic ends the program without
	// another Update, which the content cannot see. Only Run calls it, not a
	// program started with tea.NewProgram directly. Not part of lattice's shell.
	OnExit func(err error)
}

// App is a Bubble Tea model that hosts content, chrome, and overlays.
type App struct {
	content Content

	width  int
	height int

	headerFn    func(Context) string
	footerFn    func(Context) string
	windowTitle string
	titleFn     func(Context) string
	fullOverlay bool
	altScreen   bool
	mouse       bool
	mouseFn     func() bool
	onExit      func(error)
	// watchBackground is set by Run, which also undoes the terminal modes it
	// implies once the program has ended.
	watchBackground bool

	overlays OverlayStack
	keys     KeyMap
	commands *CommandRegistry

	// selection is the block of cells being dragged over, and frame the last
	// rendered view it is read from.
	selection selection
	frame     string

	// status is an optional one-line status message apps can set.
	status string
}

// New constructs an App shell. The returned value implements tea.Model.
func New(opts Options) *App {
	alt := true
	if opts.AltScreen != nil {
		alt = *opts.AltScreen
	}
	fullOverlay := true
	if opts.FullscreenOverlay != nil {
		fullOverlay = *opts.FullscreenOverlay
	}

	a := &App{
		content:     opts.Content,
		headerFn:    opts.Header,
		footerFn:    opts.Footer,
		windowTitle: opts.WindowTitle,
		titleFn:     opts.WindowTitleFunc,
		fullOverlay: fullOverlay,
		altScreen:   alt,
		mouse:       opts.Mouse,
		mouseFn:     opts.MouseFunc,
		onExit:      opts.OnExit,
		commands:    NewCommandRegistry(),
	}

	if !opts.DisableDefaultKeys {
		a.keys.Bind(DefaultQuitBindings()...)
	}
	if len(opts.QuitKeys) > 0 {
		a.keys.Bind(Binding{
			Keys:    opts.QuitKeys,
			Command: CmdQuit,
			Help:    "quit",
			Global:  true,
		})
	}
	a.keys.Bind(opts.Bindings...)

	a.registerBuiltinCommands()
	return a
}

func (a *App) registerBuiltinCommands() {
	a.commands.Register(Command{
		ID:    CmdQuit,
		Title: "Quit",
		Run: func(*App) tea.Cmd {
			return tea.Quit
		},
	})
	a.commands.Register(Command{
		ID:    CmdPopOverlay,
		Title: "Close overlay",
		Run: func(app *App) tea.Cmd {
			app.overlays.Pop()
			return nil
		},
	})
}

// Size returns the last known terminal size.
func (a *App) Size() (width, height int) { return a.width, a.height }

// Commands returns the command registry.
func (a *App) Commands() *CommandRegistry { return a.commands }

// Keys returns a pointer to the keymap for additional Bind calls.
func (a *App) Keys() *KeyMap { return &a.keys }

// SetStatus sets a short status string (available to chrome helpers).
func (a *App) SetStatus(s string) { a.status = s }

// Status returns the status string.
func (a *App) Status() string { return a.status }

// PushOverlay shows an overlay on top (captures input).
func (a *App) PushOverlay(o Overlay) tea.Cmd { return a.overlays.Push(o) }

// PopOverlay closes the top overlay if any.
func (a *App) PopOverlay() { a.overlays.Pop() }

// OverlayOpen reports whether an overlay is active.
func (a *App) OverlayOpen() bool { return a.overlays.Open() }

// TopOverlay returns the top overlay, or nil when none is open.
func (a *App) TopOverlay() Overlay { return a.overlays.Top() }

// Content returns the current content.
func (a *App) Content() Content { return a.content }

// SetContent replaces the main content without initializing it. When the
// terminal size is already known the new content is sized immediately —
// otherwise it would render unsized until the next resize event.
func (a *App) SetContent(c Content) {
	a.content = c
	if c != nil && a.width > 0 && a.height > 0 {
		ctx := a.Context()
		PropagateSize(c, ctx.Width, ctx.MainHeight)
	}
}

// RegisterCommand adds a command and optional key binding. Registering with a
// built-in ID (e.g. CmdQuit) replaces the built-in behavior.
func (a *App) RegisterCommand(c Command, keys ...string) {
	a.commands.Register(c)
	if len(keys) > 0 {
		a.keys.Bind(Binding{
			Keys:    keys,
			Command: c.ID,
			Help:    c.Title,
		})
	}
}

// RunCommand executes a command by ID.
func (a *App) RunCommand(id string) tea.Cmd {
	c, ok := a.commands.Get(id)
	if !ok || c.Run == nil {
		return nil
	}
	return c.Run(a)
}

// Context builds the current frame context.
func (a *App) Context() Context {
	header, footer := a.chrome()
	return a.contextFor(header, footer)
}

// contextFor builds the frame context from already-rendered chrome, so
// callers that need the chrome strings themselves (View) evaluate the header
// and footer functions only once per frame.
func (a *App) contextFor(header, footer string) Context {
	r := ComputeRegion(max(a.width, 1), max(a.height, 1), header, footer)
	return Context{
		Width:       a.width,
		Height:      a.height,
		MainHeight:  r.Main,
		OverlayOpen: a.overlays.Open(),
		Chrome:      r,
	}
}

func (a *App) chrome() (header, footer string) {
	ctx := Context{
		Width:       a.width,
		Height:      a.height,
		OverlayOpen: a.overlays.Open(),
	}
	if a.headerFn != nil {
		header = a.headerFn(ctx)
	}
	if a.footerFn != nil {
		footer = a.footerFn(ctx)
	}
	return header, footer
}

// Init implements tea.Model.
func (a *App) Init() tea.Cmd {
	var cmds []tea.Cmd
	if a.watchBackground {
		// Ask the terminal to report light/dark appearance changes.
		cmds = append(cmds, tea.Raw(ansi.SetModeLightDark))
	}
	if a.content != nil {
		cmds = append(cmds, a.content.Init())
	}
	return tea.Batch(cmds...)
}

// Update implements tea.Model.
func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if msg, ok := msg.(tea.WindowSizeMsg); ok {
		a.width = msg.Width
		a.height = msg.Height
		ctx := a.Context()
		PropagateSize(a.content, ctx.Width, ctx.MainHeight)
	}

	var cmds []tea.Cmd

	// A long-running program outlives the background it started on: the
	// terminal theme can follow the system appearance. Re-query on an
	// appearance report, and on focus for terminals that send none.
	switch msg := msg.(type) {
	case tea.BackgroundColorMsg:
		tui.SetDarkBackground(msg.IsDark())
	case uv.DarkColorSchemeEvent, uv.LightColorSchemeEvent, tea.FocusMsg:
		if a.watchBackground {
			cmds = append(cmds, tea.RequestBackgroundColor)
		}
	}

	// Quit wins over everything, including open overlays.
	if key, ok := msg.(tea.KeyPressMsg); ok {
		if cmdID, matched := a.keys.Match(KeyString(key), true); matched && cmdID == CmdQuit {
			return a, a.RunCommand(CmdQuit)
		}
	}

	if cmd, consumed := a.updateSelection(msg); consumed {
		return a, cmd
	}

	// An open overlay captures input messages. Non-input messages are also
	// offered to the overlay for its private async work, then continue to
	// Content (resize and background results must not disappear merely
	// because a modal is open).
	if a.overlays.Open() {
		cmd, _ := a.overlays.Update(msg)
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
		if isInputMsg(msg) {
			return a, tea.Batch(cmds...)
		}
	}

	// Bound keys run their command instead of reaching Content.
	if key, ok := msg.(tea.KeyPressMsg); ok && !a.overlays.Open() {
		if cmdID, matched := a.keys.Match(KeyString(key), false); matched {
			return a, tea.Batch(append(cmds, a.RunCommand(cmdID))...)
		}
	}

	if a.content != nil {
		var cmd tea.Cmd
		a.content, cmd = a.content.Update(msg)
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	return a, tea.Batch(cmds...)
}

// isInputMsg reports messages exclusively owned by an open overlay.
func isInputMsg(msg tea.Msg) bool {
	switch msg.(type) {
	case tea.KeyPressMsg, tea.KeyReleaseMsg, tea.MouseMsg, tea.PasteMsg, tea.PasteStartMsg, tea.PasteEndMsg:
		return true
	default:
		return false
	}
}

// View implements tea.Model.
func (a *App) View() tea.View {
	if a.width == 0 || a.height == 0 {
		return tea.NewView("")
	}

	// Render the chrome once per frame; Context() would evaluate the header
	// and footer functions a second time.
	w, h := max(a.width, 1), max(a.height, 1)
	header, footer := a.chrome()
	ctx := a.contextFor(header, footer)

	var body string
	if a.overlays.Open() && a.fullOverlay {
		body = a.overlays.View(w, h)
	} else {
		main := ""
		switch {
		case a.overlays.Open():
			main = a.overlays.View(w, ctx.MainHeight)
		case a.content != nil:
			main = a.content.View(ctx)
		}
		body = Frame(w, h, header, main, footer)
	}

	a.frame = body
	if a.selection.visible {
		body = highlightSelection(body, a.selection)
	}

	v := tea.NewView(body)
	v.AltScreen = a.altScreen
	v.ReportFocus = a.watchBackground
	title := a.windowTitle
	if a.titleFn != nil {
		if t := a.titleFn(ctx); t != "" {
			title = t
		}
	}
	if title != "" {
		v.WindowTitle = title
	}
	mouse := a.mouse
	if a.mouseFn != nil {
		mouse = a.mouseFn()
	}
	if mouse {
		v.MouseMode = tea.MouseModeCellMotion
	}
	return v
}

// Run is a convenience for tea.NewProgram(a, opts...).Run() that calls OnExit
// once the program has ended.
func (a *App) Run(opts ...tea.ProgramOption) (tea.Model, error) {
	a.watchBackground = true
	model, err := tea.NewProgram(a, opts...).Run()
	// Bubble Tea does not know about this mode, so it would stay enabled and
	// the terminal would keep reporting appearance changes to the shell.
	_, _ = os.Stdout.WriteString(ansi.ResetModeLightDark)
	if a.onExit != nil {
		a.onExit(err)
	}
	return model, err
}
