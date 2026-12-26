package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	qt "github.com/mappu/miqt/qt6"
	"github.com/mappu/miqt/qt6/mainthread"
)

func TestTermFinishPreservesOutput(t *testing.T) {
	tm := newTestTerm(t)
	tm.Write([]byte("last output"))
	read := make(chan error, 1)
	go func() {
		_, err := tm.in.Read(make([]byte, 1))
		read <- err
	}()
	// The shell worker finishes the terminal before updating its tab on Qt.
	tm.finish()
	tm.finish()
	select {
	case err := <-read:
		if !errors.Is(err, io.EOF) {
			t.Errorf("finished input: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("finished terminal left its input reader blocked")
	}
	if _, err := tm.Write([]byte("late output")); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("output after finish: %v", err)
	}
	mainthread.Wait(func() {
		tm.input(func() { t.Error("finished terminal accepted input") })
		tm.sel.on, tm.sel.a, tm.sel.b = true, cellPos{0, 0}, cellPos{0, 11}
		if got := tm.selectionText(); got != "last output" {
			t.Errorf("finished terminal lost its output: %q", got)
		}
		tm.w.Grab()
	})
}

func TestInputQueueCloseDiscardsPendingInput(t *testing.T) {
	q := newByteQueue()
	q.Write([]byte("unsent command"))
	q.Close()
	q.Close()
	if n, err := q.Read(make([]byte, 32)); n != 0 || !errors.Is(err, io.EOF) {
		t.Errorf("closed queue retained input: %d, %v", n, err)
	}
	if _, err := q.Write([]byte("late input")); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("closed queue accepted input: %v", err)
	}
}

// newTestTerm makes an 80x24 terminal, closed when the test ends.
func newTestTerm(t *testing.T) *term {
	var tm *term
	mainthread.Wait(func() {
		tm = newTerm()
		tm.w.Resize(int(80*tm.cw)+1, int(24*tm.ch)+1)
		tm.relayout()
	})
	t.Cleanup(func() { mainthread.Wait(func() { tm.close(); tm.w.DeleteLater() }) })
	return tm
}

// sent waits for the input the terminal queued for the device and takes it.
func (tm *term) sent(want int) string {
	deadline := time.Now().Add(time.Second)
	for {
		tm.in.mu.Lock()
		s := string(tm.in.buf)
		if len(s) >= want || time.Now().After(deadline) {
			tm.in.buf = nil
			tm.in.mu.Unlock()
			return s
		}
		tm.in.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
}

func TestTermOutput(t *testing.T) {
	tm := newTestTerm(t)
	if c, r := tm.Size(); c != 80 || r != 24 {
		t.Fatalf("size %dx%d", c, r)
	}
	tm.Write([]byte("hello \x1b[1;31mred\x1b[0m wide:世界\r\n\x1b[7mrev"))
	mainthread.Wait(func() {
		tm.mu.Lock()
		c := tm.cellAt(0, 6)
		w := tm.cellAt(0, 15)
		tm.mu.Unlock()
		if c.Content != "r" || c.Style.Fg != ansi.BasicColor(1) {
			t.Errorf("cell %q fg %v", c.Content, c.Style.Fg)
		}
		if w.Content != "世" || w.Width != 2 {
			t.Errorf("wide cell %q width %d", w.Content, w.Width)
		}
		tm.w.Grab() // paints, colors, wide characters and the cursor included

		tm.sel.on, tm.sel.a, tm.sel.b = true, cellPos{0, 6}, cellPos{1, 2}
		if got := tm.selectionText(); got != "red wide:世界\nre" {
			t.Errorf("selection %q", got)
		}
	})
}

func TestTermKeys(t *testing.T) {
	tm := newTestTerm(t)
	press := func(key qt.Key, mods qt.KeyboardModifier, text string) string {
		var s string
		mainthread.Wait(func() {
			e := qt.NewQKeyEvent3(qt.QEvent__KeyPress, int(key), mods, text)
			defer e.Delete()
			tm.key(e)
		})
		s = tm.sent(1)
		return s
	}
	for _, c := range []struct {
		key  qt.Key
		mods qt.KeyboardModifier
		text string
		want string
	}{
		{qt.Key_A, 0, "a", "a"},
		{qt.Key_Return, 0, "\r", "\r"},
		{qt.Key_Backspace, 0, "\x08", "\x7f"},
		{qt.Key_Up, 0, "", "\x1b[A"},
		{qt.Key_C, ctrlModifier, "\x03", "\x03"},
		{qt.Key_X, qt.AltModifier, "x", "\x1bx"},
		{qt.Key_Backtab, qt.ShiftModifier, "", "\x1b[Z"},
		{qt.Key_Tab, 0, "\t", "\t"},
		{qt.Key_Bar, qt.GroupSwitchModifier, "|", "|"},                // AltGr on Windows
		{qt.Key_Bar, ctrlModifier | qt.AltModifier, "|", "|"},         // AltGr undetected
		{qt.Key_A, ctrlModifier | qt.AltModifier, "\x01", "\x1b\x01"}, // Ctrl+Alt+A
	} {
		if got := press(c.key, c.mods, c.text); got != c.want {
			t.Errorf("key %x mods %x: sent %q, want %q", c.key, c.mods, got, c.want)
		}
	}

	// Application cursor keys, as vim and less ask for.
	tm.Write([]byte("\x1b[?1h"))
	if got := press(qt.Key_Up, 0, ""); got != "\x1bOA" {
		t.Errorf("application mode up: %q", got)
	}
}

func TestTermReplies(t *testing.T) {
	tm := newTestTerm(t)
	// A cursor position query is answered through the emulator's pipe, which
	// must not block the output.
	done := make(chan struct{})
	go func() {
		tm.Write([]byte("abc\x1b[6n"))
		tm.Write([]byte("\x1b[6n"))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("output blocked on the reply")
	}
	if got := tm.sent(12); got != "\x1b[1;4R\x1b[1;4R" {
		t.Fatalf("replies %q", got)
	}
}

func TestTermHistory(t *testing.T) {
	tm := newTestTerm(t)
	var b strings.Builder
	for i := range 100 {
		b.WriteString("line\r\n")
		_ = i
	}
	tm.Write([]byte(b.String()))
	mainthread.Wait(func() {
		settle()
		e := qt.NewQKeyEvent3(qt.QEvent__KeyPress, int(qt.Key_PageUp), qt.ShiftModifier, "")
		tm.key(e)
		e.Delete()
		if tm.scroll != 23 {
			t.Errorf("scrolled %d lines, want a page of 23", tm.scroll)
		}
		tm.w.Grab()
		// Typing returns to the live screen.
		e = qt.NewQKeyEvent3(qt.QEvent__KeyPress, int(qt.Key_A), 0, "a")
		tm.key(e)
		e.Delete()
		if tm.scroll != 0 {
			t.Errorf("still scrolled %d after typing", tm.scroll)
		}
	})
}

func TestTermFontChangeAndClose(t *testing.T) {
	tm := newTestTerm(t)
	tm.Write([]byte("\x1b[1;4;9;31;44mstyled output\x1b[0m"))
	mainthread.Wait(func() {
		font := qt.NewQFont5(tm.font)
		defer font.Delete()
		for range 3 {
			font.SetPointSize(max(1, font.PointSize()) + 1)
			tm.w.SetFont(font)
			tm.w.Grab()
		}
		tm.close()
		tm.close()
		// Deferred widget events must not recreate or use resources after close.
		font.SetPointSize(max(1, font.PointSize()) + 1)
		tm.w.SetFont(font)
		tm.w.Grab()
	})
}

func TestTermHistoryStaysAnchored(t *testing.T) {
	for _, capacity := range []int{20, 200} {
		t.Run(fmt.Sprint(capacity), func(t *testing.T) {
			tm := newTestTerm(t)
			mainthread.Wait(func() {
				tm.emu.SetScrollbackSize(capacity)
				for i := range 60 {
					tm.Write([]byte(fmt.Sprintf("line%03d\r\n", i)))
				}
				tm.w.Grab()
				tm.scroll = 10
				line := tm.emu.ScrollbackLen() - tm.scroll
				tm.sel.on, tm.sel.a, tm.sel.b = true, cellPos{line, 0}, cellPos{line, 7}
				want := tm.selectionText()
				// Both writes arrive before Qt can run the queued repaint callback.
				tm.Write([]byte("new output\r\n"))
				tm.Write([]byte("new output\r\n"))
				if got := tm.selectionText(); got != want {
					t.Errorf("output changed selection from %q to %q", want, got)
				}
				if tm.scroll != 12 || tm.sel.a.line != tm.emu.ScrollbackLen()-tm.scroll {
					t.Errorf("output moved the viewport: scroll=%d selection=%d", tm.scroll, tm.sel.a.line)
				}
				tm.w.Grab()
				if tm.scroll != 12 {
					t.Error("paint applied the scroll adjustment twice")
				}
			})
		})
	}
}

func TestTermHistoryInvalidatesDiscardedSelection(t *testing.T) {
	for _, change := range []struct{ name, output string }{
		{"eviction", "new\r\n"},
		{"clear and refill", "\x1b[3J" + strings.Repeat("new\r\n", 60)},
		{"alternate screen", "\x1b[?1049h"},
	} {
		t.Run(change.name, func(t *testing.T) {
			tm := newTestTerm(t)
			mainthread.Wait(func() {
				tm.emu.SetScrollbackSize(20)
				tm.Write([]byte(strings.Repeat("old\r\n", 60)))
				tm.w.Grab()
				tm.scroll = 20
				tm.sel.on, tm.sel.a, tm.sel.b = true, cellPos{0, 0}, cellPos{0, 3}
				if got := tm.selectionText(); got != "old" {
					t.Errorf("initial selection %q", got)
				}
				tm.Write([]byte(change.output))
				if got := tm.selectionText(); got != "" || tm.sel.on {
					t.Errorf("discarded selection still copied %q", got)
				}
				if change.name == "alternate screen" && tm.scroll != 0 {
					t.Error("alternate screen retained history offset")
				}
			})
		})
	}
}

func TestTermBlankHistoryDropsAmbiguousSelection(t *testing.T) {
	tm := newTestTerm(t)
	mainthread.Wait(func() {
		tm.emu.SetScrollbackSize(20)
		tm.Write([]byte(strings.Repeat("\r\n", 60) + "marked"))
		tm.w.Grab()
		tm.scroll = 10
		line := tm.emu.ScrollbackLen() + tm.rows - 1
		tm.sel.on, tm.sel.a, tm.sel.b = true, cellPos{line, 0}, cellPos{line, 6}
		if got := tm.selectionText(); got != "marked" {
			t.Errorf("initial selection %q", got)
		}
		tm.Write([]byte("\r\nnew\r\n"))
		if got := tm.selectionText(); got != "" {
			t.Errorf("ambiguous selection copied %q", got)
		}
		if tm.scroll != 20 {
			t.Errorf("blank history jumped to recent output: scroll=%d", tm.scroll)
		}
	})
}

// A drag held past the top scrolls into the history and selects more than a
// screen, Shift+click does the same without dragging.
func TestTermSelectsAcrossPages(t *testing.T) {
	tm := newTestTerm(t)
	mainthread.Wait(func() {
		var want []string
		for i := range 100 {
			want = append(want, fmt.Sprintf("line%03d", i))
		}
		tm.Write([]byte(strings.Join(want, "\r\n")))
		send := func(kind int, x, y float64, mods qt.KeyboardModifier) {
			typ, btn := qt.QEvent__MouseButtonPress, qt.LeftButton
			switch kind {
			case moveEvent:
				typ, btn = qt.QEvent__MouseMove, qt.NoButton
			case releaseEvent:
				typ = qt.QEvent__MouseButtonRelease
			}
			p := qt.NewQPointF3(x, y)
			defer p.Delete()
			e := qt.NewQMouseEvent2(typ, p, p, btn, qt.LeftButton, mods)
			defer e.Delete()
			tm.mouse(e, kind)
		}
		bottom := float64(tm.rows)*tm.ch - 1
		check := func(how string) {
			t.Helper()
			if got := tm.selectionText(); got != strings.Join(want, "\n") {
				t.Errorf("%s selected %d lines, want %d", how, strings.Count(got, "\n")+1, len(want))
			}
		}

		send(pressEvent, 7*tm.cw+1, bottom, 0)
		send(moveEvent, 0, -5*tm.ch, 0)
		if !tm.dragScroll.IsActive() {
			t.Error("dragging past the top doesn't scroll")
		}
		for range 50 {
			tm.dragScrollTick()
		}
		check("dragging up")
		send(moveEvent, 0, tm.ch, 0)
		if tm.dragScroll.IsActive() {
			t.Error("still scrolling with the pointer back inside")
		}
		send(moveEvent, 0, 0, 0)
		send(releaseEvent, 0, 0, 0)
		check("releasing")

		// Click at the top of the history, page down, Shift+click at the end.
		send(pressEvent, 0, 0, 0)
		send(releaseEvent, 0, 0, 0)
		tm.scrollBy(-1000)
		if tm.sel.on || tm.scroll != 0 {
			t.Errorf("scrolling after a click: selected %v, scroll %d", tm.sel.on, tm.scroll)
		}
		send(pressEvent, 7*tm.cw-1, bottom, qt.ShiftModifier)
		send(releaseEvent, 7*tm.cw-1, bottom, qt.ShiftModifier)
		check("Shift+click")

		// Scrolling with the button held extends the selection too.
		send(pressEvent, 7*tm.cw+1, bottom, 0)
		send(moveEvent, 0, 0, 0)
		tm.scrollBy(1000)
		check("scrolling while dragging")

		// A shell that asks for the mouse midway doesn't get the drag's release.
		tm.Write([]byte("\x1b[?1000h"))
		send(releaseEvent, 0, 0, 0)
		if tm.sel.dragging || tm.dragScroll.IsActive() {
			t.Error("drag didn't end")
		}
		check("releasing in mouse mode")
	})
}

// Touchpads send a line's movement in several small steps.
func TestTermWheelSmallSteps(t *testing.T) {
	tm := newTestTerm(t)
	tm.Write([]byte(strings.Repeat("line\r\n", 100)))
	mainthread.Wait(func() {
		p := qt.NewQPointF3(1, 1)
		defer p.Delete()
		none, step := qt.NewQPoint(), qt.NewQPoint2(0, 15)
		defer none.Delete()
		defer step.Delete()
		for range 8 {
			e := qt.NewQWheelEvent(p, p, *none, *step, qt.NoButton, 0, qt.NoScrollPhase, false)
			tm.wheel(e)
			e.Delete()
		}
		if tm.scroll != 3 {
			t.Errorf("a notch in small steps scrolled %d lines, want 3", tm.scroll)
		}
	})
}

// The history setting applies to new and open terminals, a shorter one drops
// the oldest lines and keeps the view and selection on theirs.
func TestTermHistorySetting(t *testing.T) {
	ui(t, func() {
		if n := newShell(t).emu.Scrollback().MaxLines(); n != 5000 {
			t.Errorf("default history %d lines", n)
		}
		setPref("terminalHistory", "20000")
		tm := newShell(t)
		if n := tm.emu.Scrollback().MaxLines(); n != 20000 {
			t.Errorf("new terminal keeps %d lines", n)
		}
		tm.w.Resize(int(80*tm.cw)+1, int(24*tm.ch)+1)
		tm.relayout()
		for i := range 6000 {
			fmt.Fprintf(tm, "line%04d\r\n", i)
		}
		tm.scrollBy(500)
		top := tm.posAt(0, 0)
		tm.sel.on, tm.sel.a, tm.sel.b = true, top, cellPos{top.line, 8}
		want := tm.selectionText()

		setPref("terminalHistory", "1000")
		applyHistory()
		if n := tm.emu.ScrollbackLen(); n != 1000 {
			t.Errorf("%d lines left, want 1000", n)
		}
		if got := tm.selectionText(); want == "" || got != want || tm.posAt(0, 0) != tm.sel.a || tm.scroll != 500 {
			t.Errorf("shortening moved the selection from %q to %q, scroll %d", want, got, tm.scroll)
		}

		tm.scrollBy(500) // the oldest line kept, gone after another cut
		tm.sel.a, tm.sel.b = cellPos{0, 0}, cellPos{0, 8}
		tm.setHistory(100)
		if tm.scroll != 100 || tm.sel.on {
			t.Errorf("after dropping the lines in view: scroll %d, selected %v", tm.scroll, tm.sel.on)
		}
	})
}

// newShell adds a terminal to the open shells, for the current test's window.
func newShell(t *testing.T) *term {
	st := &shellTab{t: newTerm(), title: "test"}
	shells = append(shells, st)
	tabs.AddTab2(st.t.w, icon("terminal"), st.title)
	return st.t
}
