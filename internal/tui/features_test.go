package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/affer-dev/affer/internal/schema"
)

func TestParseLoopSpec(t *testing.T) {
	cases := []struct {
		name      string
		args      string
		wantAct   string
		wantErr   bool
		wantEvery time.Duration
		wantPrm   string
	}{
		{name: "empty is status", args: "", wantAct: "status"},
		{name: "status word", args: "status", wantAct: "status"},
		{name: "stop", args: "stop", wantAct: "stop"},
		{name: "off", args: "off", wantAct: "stop"},
		{name: "simple interval", args: "30m check deploys", wantAct: "set", wantEvery: 30 * time.Minute, wantPrm: "check deploys"},
		{name: "every prefix", args: "every 1h poll CI", wantAct: "set", wantEvery: time.Hour, wantPrm: "poll CI"},
		{name: "seconds", args: "15s tick", wantAct: "set", wantEvery: 15 * time.Second, wantPrm: "tick"},
		{name: "days", args: "2d weekly report", wantAct: "set", wantEvery: 48 * time.Hour, wantPrm: "weekly report"},
		{name: "fractional", args: "1.5h half hourly", wantAct: "set", wantEvery: 90 * time.Minute, wantPrm: "half hourly"},
		{name: "multiword prompt", args: "10m check deploy status and roll back on failure", wantAct: "set", wantEvery: 10 * time.Minute, wantPrm: "check deploy status and roll back on failure"},
		{name: "interval only", args: "30m", wantErr: true},
		{name: "bad unit", args: "30x do thing", wantErr: true},
		{name: "no digits", args: "soon do thing", wantErr: true},
		{name: "too small", args: "5s tick", wantErr: true},
		{name: "too large", args: "8d tick", wantErr: true},
		{name: "upper case unit", args: "30M caps", wantAct: "set", wantEvery: 30 * time.Minute, wantPrm: "caps"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			every, prompt, action, err := ParseLoopSpec(tc.args)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseLoopSpec(%q) = (%v,%q,%q), want error", tc.args, every, prompt, action)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseLoopSpec(%q) unexpected error: %v", tc.args, err)
			}
			if action != tc.wantAct {
				t.Fatalf("action=%q want %q", action, tc.wantAct)
			}
			if tc.wantAct == "set" {
				if every != tc.wantEvery {
					t.Fatalf("every=%v want %v", every, tc.wantEvery)
				}
				if prompt != tc.wantPrm {
					t.Fatalf("prompt=%q want %q", prompt, tc.wantPrm)
				}
			}
		})
	}
}

func TestGoalLifecycle(t *testing.T) {
	a := &App{}
	if got := a.GoalStatus(); !strings.Contains(got, "no active goal") {
		t.Fatalf("GoalStatus with no goal = %q", got)
	}
	if a.PauseGoal() || a.ResumeGoal() || a.ClearGoal() {
		t.Fatal("goal ops should report false with no goal")
	}
	a.SetGoal("ship the release")
	if got := a.GoalStatus(); !strings.Contains(got, "active") || !strings.Contains(got, "ship the release") {
		t.Fatalf("GoalStatus = %q", got)
	}
	if !a.PauseGoal() {
		t.Fatal("PauseGoal should succeed")
	}
	if got := a.GoalStatus(); !strings.Contains(got, "paused") {
		t.Fatalf("paused GoalStatus = %q", got)
	}
	if !a.ResumeGoal() {
		t.Fatal("ResumeGoal should succeed")
	}
	if !a.ClearGoal() {
		t.Fatal("ClearGoal should succeed")
	}
	if got := a.GoalStatus(); !strings.Contains(got, "no active goal") {
		t.Fatalf("GoalStatus after clear = %q", got)
	}
	// noteGoalContext must not panic with nil Agent or empty goal.
	a.noteGoalContext("s1")
	a.SetGoal("x")
	a.noteGoalContext("s1") // nil Agent -> no-op
}

func TestLoopLifecycle(t *testing.T) {
	a := &App{}
	if got := a.LoopStatus(); !strings.Contains(got, "no active loop") {
		t.Fatalf("LoopStatus = %q", got)
	}
	if a.StopLoop() {
		t.Fatal("StopLoop with no loop should be false")
	}
	if _, ok := a.LoopDue(); ok {
		t.Fatal("LoopDue before SetLoop should be false")
	}

	a.SetLoop(50*time.Millisecond, "check status")
	if got := a.LoopStatus(); !strings.Contains(got, "check status") || !strings.Contains(got, "loop every") {
		t.Fatalf("LoopStatus = %q", got)
	}
	// Not due immediately (next = now + interval).
	if p, ok := a.LoopDue(); ok {
		t.Fatalf("LoopDue too early: %q", p)
	}
	time.Sleep(60 * time.Millisecond)
	p, ok := a.LoopDue()
	if !ok || p != "check status" {
		t.Fatalf("LoopDue = %q,%v", p, ok)
	}
	// Schedule advanced: not due again right away.
	if _, ok := a.LoopDue(); ok {
		t.Fatal("LoopDue should not fire twice in a row")
	}
	if !a.StopLoop() {
		t.Fatal("StopLoop should report active loop")
	}
	if got := a.LoopStatus(); !strings.Contains(got, "no active loop") {
		t.Fatalf("LoopStatus after stop = %q", got)
	}
}

func TestEffortOverride(t *testing.T) {
	a := &App{}
	a.effortDefault = "medium"
	a.effort = "medium"
	if got := a.CurrentEffort(); got != "medium" {
		t.Fatalf("CurrentEffort = %q", got)
	}
	if got := a.EffortDefault(); got != "medium" {
		t.Fatalf("EffortDefault = %q", got)
	}
	a.SetEffort("high")
	if got := a.CurrentEffort(); got != "high" {
		t.Fatalf("after SetEffort CurrentEffort = %q", got)
	}
	a.SetEffort("default")
	if got := a.CurrentEffort(); got != "medium" {
		t.Fatalf("after reset CurrentEffort = %q", got)
	}
}

func TestCopyAssistantText(t *testing.T) {
	orig := writeClipboard
	defer func() { writeClipboard = orig }()

	var copied []string
	writeClipboard = func(text string) error {
		copied = append(copied, text)
		return nil
	}

	a := &App{VM: NewViewModel()}
	a.VM.Messages = []*MessageView{
		{Role: schema.RoleUser, Text: "question"},
		{Role: schema.RoleAssistant, Text: "first answer"},
		{Role: schema.RoleAssistant, Text: "   "}, // whitespace-only skipped
		{Role: schema.RoleAssistant, Text: "second answer"},
	}

	n, err := a.CopyAssistantText(1)
	if err != nil {
		t.Fatalf("CopyAssistantText(1): %v", err)
	}
	if n != len([]rune("second answer")) {
		t.Fatalf("copied %d runes", n)
	}
	n, err = a.CopyAssistantText(2)
	if err != nil {
		t.Fatalf("CopyAssistantText(2): %v", err)
	}
	if n != len([]rune("first answer")) {
		t.Fatalf("copied %d runes", n)
	}
	if len(copied) != 2 || copied[0] != "second answer" || copied[1] != "first answer" {
		t.Fatalf("clipboard got %q", copied)
	}
	if _, err := a.CopyAssistantText(3); err == nil {
		t.Fatal("expected error for missing 3rd response")
	}

	writeClipboard = func(string) error { return errors.New("no clipboard") }
	if _, err := a.CopyAssistantText(1); err == nil || !strings.Contains(err.Error(), "no clipboard") {
		t.Fatalf("clipboard error not propagated: %v", err)
	}
}

func TestCopyAssistantTextEmptyVM(t *testing.T) {
	a := &App{}
	if _, err := a.CopyAssistantText(1); err == nil {
		t.Fatal("expected error with nil VM")
	}
}

func TestRecapSummary(t *testing.T) {
	a := &App{}
	a.sessionTitle = "demo"
	a.sessionID = "sess_x"
	a.modelRef = "openai/gpt-5"
	a.effort = "high"
	a.VM = NewViewModel()
	a.VM.Messages = []*MessageView{
		{Role: schema.RoleUser, Text: "hi"},
		{Role: schema.RoleAssistant, Text: "yo"},
	}
	got := a.RecapSummary()
	for _, want := range []string{"demo", "sess_x", "openai/gpt-5", "effort high", "1 turn"} {
		if !strings.Contains(got, want) {
			t.Fatalf("recap %q missing %q", got, want)
		}
	}
}

func TestAppendFeedback(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a := &App{}
	path, err := a.AppendFeedback("it works")
	if err != nil {
		t.Fatalf("AppendFeedback: %v", err)
	}
	if !strings.HasSuffix(path, "feedback.jsonl") {
		t.Fatalf("path = %q", path)
	}
	if got := a.FeedbackPath(); got != path {
		t.Fatalf("FeedbackPath = %q want %q", got, path)
	}
}
