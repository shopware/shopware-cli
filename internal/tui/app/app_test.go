package app

import (
	"image/color"
	"io"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/tui"
)

func keyPress(code rune) tea.KeyPressMsg {
	return tea.KeyPressMsg(tea.Key{
		Code: code,
		Text: string(code),
	})
}

func ctrlC() tea.KeyPressMsg {
	return tea.KeyPressMsg(tea.Key{
		Code: 'c',
		Mod:  tea.ModCtrl,
	})
}

// testOverlay closes on esc, emitting a result.
type testOverlay struct {
	inited bool
	seen   []tea.Msg
}

type overlayResultMsg struct{}

func (o *testOverlay) Init() tea.Cmd { o.inited = true; return nil }
func (o *testOverlay) ID() string    { return "test" }

func (o *testOverlay) Update(msg tea.Msg) (Overlay, tea.Cmd) {
	o.seen = append(o.seen, msg)
	if key, ok := msg.(tea.KeyPressMsg); ok && KeyString(key) == "esc" {
		return nil, Emit(overlayResultMsg{})
	}
	return o, nil
}

func (o *testOverlay) View(width, height int) string { return "OVERLAY" }

func TestFrameLayout(t *testing.T) {
	out := Frame(20, 6, "header", "line1\nline2", "footer")
	lines := strings.Split(out, "\n")
	require.Len(t, lines, 6)
	assert.Equal(t, "header", lines[0])
	assert.Equal(t, "line1", lines[1])
	assert.Equal(t, "line2", lines[2])
	assert.Equal(t, "", lines[3], "main is padded to fill")
	assert.Equal(t, "footer", lines[5])
}

func TestFrameTruncatesOverflowingMain(t *testing.T) {
	out := Frame(10, 3, "h", "1\n2\n3\n4\n5", "f")
	lines := strings.Split(out, "\n")
	require.Len(t, lines, 3)
	assert.Equal(t, []string{"h", "1", "f"}, lines)
}

func TestComputeRegionClampsChrome(t *testing.T) {
	r := ComputeRegion(10, 3, "a\nb\nc", "x\ny\nz")
	assert.Equal(t, 3, r.Height)
	assert.GreaterOrEqual(t, r.Main, 1, "main survives oversized chrome")
	assert.Equal(t, r.Height, r.Header+r.Main+r.Footer)
}

func TestOverlayStackNilCloseAndResult(t *testing.T) {
	var stack OverlayStack
	assert.False(t, stack.Open())

	o := &testOverlay{}
	stack.Push(o)
	assert.True(t, o.inited, "push runs Init")
	assert.True(t, stack.Open())

	cmd, closed := stack.Update(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyEscape,
	}))
	assert.True(t, closed, "returning nil pops the overlay")
	assert.False(t, stack.Open())
	require.NotNil(t, cmd)
	assert.IsType(t, overlayResultMsg{}, cmd(), "result is emitted as a command")
}

func TestAppQuitKey(t *testing.T) {
	h := NewHarness(Options{
		Content: StaticContent{
			Text: "hello",
		},
	}, 40, 10)

	cmd := h.Send(ctrlC())
	require.NotNil(t, cmd)
	assert.IsType(t, tea.QuitMsg{}, cmd())
}

func TestAppRunCallsOnExitWithTheResult(t *testing.T) {
	var got []error
	a := New(Options{
		Content: ContentFunc{
			OnInit: func() tea.Cmd { return tea.Quit },
		},
		OnExit: func(err error) { got = append(got, err) },
	})

	_, err := a.Run(tea.WithInput(nil), tea.WithOutput(io.Discard))

	require.Len(t, got, 1)
	assert.Equal(t, err, got[0])
}

func TestAppQuitCommandOverride(t *testing.T) {
	intercepted := false
	h := NewHarness(Options{
		Content: StaticContent{
			Text: "hello",
		},
	}, 40, 10)
	h.App.RegisterCommand(Command{
		ID: CmdQuit,
		Run: func(*App) tea.Cmd {
			intercepted = true
			return nil
		},
	})

	cmd := h.Send(ctrlC())
	assert.True(t, intercepted)
	assert.Nil(t, cmd, "an overridden quit command returning nil swallows the quit")
}

func TestAppKeyBindingRunsCommand(t *testing.T) {
	ran := 0
	h := NewHarness(Options{
		Content: StaticContent{
			Text: "hello",
		},
		Bindings: []Binding{{
			Keys:    []string{"r"},
			Command: "test.run",
		}},
	}, 40, 10)
	h.App.Commands().Register(Command{
		ID:  "test.run",
		Run: func(*App) tea.Cmd { ran++; return nil },
	})

	h.Send(keyPress('r'))
	assert.Equal(t, 1, ran)

	// Non-global bindings do not fire while an overlay is open.
	h.App.PushOverlay(&testOverlay{})
	h.Send(keyPress('r'))
	assert.Equal(t, 1, ran, "overlay captures the bound key")
}

func TestAppChromeAndContent(t *testing.T) {
	h := NewHarness(Options{
		Content: StaticContent{
			Text: "body",
		},
		Header: func(ctx Context) string { return "HEADER" },
		Footer: func(ctx Context) string { return "FOOTER" },
		WindowTitleFunc: func(ctx Context) string {
			return "my-title"
		},
	}, 40, 8)

	view := h.View()
	lines := strings.Split(view, "\n")
	require.Len(t, lines, 8, "frame fills the terminal height")
	assert.Equal(t, "HEADER", lines[0])
	assert.Equal(t, "body", lines[1])
	assert.Equal(t, "FOOTER", lines[7])

	assert.Equal(t, "my-title", h.App.View().WindowTitle)
}

func TestAppContextMainHeight(t *testing.T) {
	h := NewHarness(Options{
		Content: StaticContent{
			Text: "body",
		},
		Header: func(ctx Context) string { return "H1\nH2" },
		Footer: func(ctx Context) string { return "F" },
	}, 40, 10)

	ctx := h.App.Context()
	assert.Equal(t, 10, ctx.Height)
	assert.Equal(t, 7, ctx.MainHeight, "10 rows minus 2 header minus 1 footer")
}

func TestAppOverlayCapturesInput(t *testing.T) {
	recorded := ""
	releasesDelivered := 0
	var self Content
	self = ContentFunc{
		OnUpdate: func(msg tea.Msg) (Content, tea.Cmd) {
			if key, ok := msg.(tea.KeyPressMsg); ok {
				recorded += KeyString(key)
			}
			if _, ok := msg.(tea.KeyReleaseMsg); ok {
				releasesDelivered++
			}
			return self, nil
		},
		OnView: func(ctx Context) string { return "CONTENT" },
	}

	h := NewHarness(Options{
		Content: self,
	}, 40, 10)
	overlay := &testOverlay{}
	h.App.PushOverlay(overlay)

	assert.Contains(t, h.View(), "OVERLAY", "fullscreen overlay replaces the frame")

	h.Send(keyPress('x'))
	assert.Empty(t, recorded, "keys go to the overlay, not content")
	require.NotEmpty(t, overlay.seen)
	h.Send(tea.KeyReleaseMsg(tea.Key{
		Code: 'x',
		Text: "x",
	}))
	assert.Zero(t, releasesDelivered, "key releases are also owned by the overlay")

	// Non-input messages reach both overlay and content.
	type asyncMsg struct{}
	h.Send(asyncMsg{})
	assert.Contains(t, h.View(), "OVERLAY")

	// esc closes; next key reaches content again.
	h.Send(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyEscape,
	}))
	assert.False(t, h.App.OverlayOpen())
	h.Send(keyPress('y'))
	assert.Equal(t, "y", recorded)
}

func TestAppSwapContent(t *testing.T) {
	inited := false
	first := StaticContent{
		Text: "first",
	}
	second := ContentFunc{
		OnInit: func() tea.Cmd { inited = true; return nil },
		OnView: func(ctx Context) string { return "second" },
	}

	h := NewHarness(Options{
		Content: first,
	}, 40, 5)
	assert.Contains(t, h.View(), "first")

	_ = h.App.SwapContent(second)
	assert.True(t, inited, "SwapContent runs Init")
	assert.Contains(t, h.View(), "second")

	sized := &sizeLeaf{}
	_ = h.App.SwapContent(sized)
	assert.Equal(t, 40, sized.w)
	assert.Equal(t, 5, sized.h, "replacement content receives the current layout immediately")
}

func TestHarnessRunsInitCommandAndBoundsRecurringCommands(t *testing.T) {
	type initMsg struct{}
	type recurringMsg struct{}

	initSeen := false
	recurringSeen := 0
	recurring := tea.Cmd(func() tea.Msg { return recurringMsg{} })

	var content Content
	content = ContentFunc{
		OnInit: func() tea.Cmd { return Emit(initMsg{}) },
		OnUpdate: func(msg tea.Msg) (Content, tea.Cmd) {
			switch msg.(type) {
			case initMsg:
				initSeen = true
				return content, recurring
			case recurringMsg:
				recurringSeen++
				return content, recurring
			default:
				return content, nil
			}
		},
	}

	NewHarness(Options{
		Content: content,
	}, 40, 10)
	assert.True(t, initSeen)
	assert.Positive(t, recurringSeen)
	assert.LessOrEqual(t, recurringSeen, 100, "recurring commands are bounded")
}

func TestNilCommandRegistryRegisterIsSafe(t *testing.T) {
	var registry *CommandRegistry
	assert.NotPanics(t, func() {
		registry.Register(Command{
			ID: "ignored",
		})
	})
}

func TestSetContentSizesImmediately(t *testing.T) {
	a := New(Options{})
	a.Update(tea.WindowSizeMsg{
		Width:  80,
		Height: 24,
	})

	leaf := &sizeLeaf{}
	a.SetContent(leaf)

	assert.Equal(t, 80, leaf.w, "content set after the first resize is sized without waiting for the next one")
	assert.Equal(t, 24, leaf.h)
	assert.Same(t, leaf, a.Content())
}

func TestSetContentBeforeSizeIsDeferred(t *testing.T) {
	a := New(Options{})
	leaf := &sizeLeaf{}
	a.SetContent(leaf)
	assert.Zero(t, leaf.w, "no size known yet")

	a.Update(tea.WindowSizeMsg{
		Width:  60,
		Height: 20,
	})
	assert.Equal(t, 60, leaf.w, "the resize sizes the deferred content")
}

func TestOverlayStackAccessors(t *testing.T) {
	a := New(Options{})
	assert.Nil(t, a.TopOverlay())

	o := &testOverlay{}
	cmd := a.PushOverlay(o)
	if cmd != nil {
		cmd()
	}
	assert.Same(t, Overlay(o), a.TopOverlay())
	assert.True(t, a.OverlayOpen())

	a.PopOverlay()
	assert.Nil(t, a.TopOverlay())
	assert.False(t, a.OverlayOpen())
}

func TestStatusRoundTrip(t *testing.T) {
	a := New(Options{})
	assert.Empty(t, a.Status())
	a.SetStatus("busy")
	assert.Equal(t, "busy", a.Status())
}

func TestAppMouseFuncDecidesMouseModePerFrame(t *testing.T) {
	capture := true
	a := New(Options{
		MouseFunc: func() bool { return capture },
	})
	a.Update(tea.WindowSizeMsg{
		Width:  40,
		Height: 10,
	})

	assert.Equal(t, tea.MouseModeCellMotion, a.View().MouseMode)

	capture = false
	assert.Equal(t, tea.MouseModeNone, a.View().MouseMode)
}

func TestAppDragSelectsABlockAndCopiesItOnRelease(t *testing.T) {
	a := New(Options{
		Mouse: true,
		Content: StaticContent{
			Text: "alpha beta\ngamma delta\nomega",
		},
	})
	a.Update(tea.WindowSizeMsg{
		Width:  20,
		Height: 5,
	})
	a.View()

	_, cmd := a.Update(tea.MouseClickMsg{
		X:      6,
		Y:      0,
		Button: tea.MouseLeft,
	})
	assert.Nil(t, cmd)
	a.Update(tea.MouseMotionMsg{
		X:      10,
		Y:      1,
		Button: tea.MouseLeft,
	})

	assert.Equal(t, "beta\ndelta", selectedText(a.frame, a.selection))
	assert.NotEqual(t, a.frame, a.View().Content, "the selection is highlighted")

	_, cmd = a.Update(tea.MouseReleaseMsg{
		X:      10,
		Y:      1,
		Button: tea.MouseLeft,
	})
	assert.NotNil(t, cmd, "releasing copies the selection")

	a.Update(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyEscape,
	}))
	assert.Equal(t, a.frame, a.View().Content, "a key press clears the highlight")
}

func TestAppClickWithoutDragCopiesNothing(t *testing.T) {
	a := New(Options{
		Mouse: true,
		Content: StaticContent{
			Text: "alpha",
		},
	})
	a.Update(tea.WindowSizeMsg{
		Width:  20,
		Height: 5,
	})
	a.View()

	a.Update(tea.MouseClickMsg{
		X:      1,
		Y:      0,
		Button: tea.MouseLeft,
	})
	_, cmd := a.Update(tea.MouseReleaseMsg{
		X:      1,
		Y:      0,
		Button: tea.MouseLeft,
	})

	assert.Nil(t, cmd)
	assert.Equal(t, a.frame, a.View().Content)
}

func TestAppWheelStillReachesContentWhileSelecting(t *testing.T) {
	_, consumed := New(Options{
		Mouse: true,
	}).updateSelection(tea.MouseWheelMsg{
		Button: tea.MouseWheelDown,
	})
	assert.False(t, consumed)
}

func TestBackgroundColorReportSwitchesAdaptivePalette(t *testing.T) {
	previous := tui.HasDarkBackground()
	t.Cleanup(func() { tui.SetDarkBackground(previous) })

	a := New(Options{})

	a.Update(tea.BackgroundColorMsg{
		Color: color.White,
	})
	assert.False(t, tui.HasDarkBackground())

	a.Update(tea.BackgroundColorMsg{
		Color: color.Black,
	})
	assert.True(t, tui.HasDarkBackground())
}
