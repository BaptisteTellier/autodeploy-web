package deploy

import (
	"strings"
	"testing"
	"time"
)

// TestStepSinceChangesWithStep: StepSince moves only when the step changes.
func TestStepSinceChangesWithStep(t *testing.T) {
	d := &Deployment{log: newTestBus(), done: make(chan struct{}), Nodes: make([]NodeStatus, 1)}
	d.setNode(0, func(ns *NodeStatus) { ns.Step = "uploading" })
	first := d.View().Nodes[0].StepSince
	if first.IsZero() {
		t.Fatal("StepSince not set on the first step")
	}
	time.Sleep(5 * time.Millisecond)
	d.setNode(0, func(ns *NodeStatus) { ns.Progress = 40 })
	if got := d.View().Nodes[0].StepSince; !got.Equal(first) {
		t.Errorf("StepSince moved without a step change: %v -> %v", first, got)
	}
	d.setNode(0, func(ns *NodeStatus) { ns.Step = "booting" })
	if got := d.View().Nodes[0].StepSince; !got.After(first) {
		t.Errorf("StepSince did not move on a step change")
	}
	if line := NodeStatusLine(0, d.View().Nodes[0]); !strings.Contains(line, `"step_since":"`) {
		t.Errorf("node event has no step_since: %q", line)
	}
}

// TestWireStageMarker: a stage marker records the stage, is not printed in
// the log, and plain lines still are (and set LastLineAt).
func TestWireStageMarker(t *testing.T) {
	d := &Deployment{log: newTestBus(), done: make(chan struct{})}
	d.wireLog(StageLine("licence"))
	d.wireLog("installing license…")
	v := d.View()
	if len(v.WireStages) != 1 || v.WireStages[0] != "licence" {
		t.Errorf("stages = %v, want [licence]", v.WireStages)
	}
	snap := d.Snapshot()
	if len(snap) != 1 || !strings.Contains(snap[0], "installing license") {
		t.Errorf("log = %q, want only the plain line", snap)
	}
	if v.LastLineAt.IsZero() {
		t.Error("LastLineAt not set")
	}
	if name, ok := ParseStageLine(StageLine("ha")); !ok || name != "ha" {
		t.Errorf("ParseStageLine = %q %v", name, ok)
	}
	if _, ok := ParseStageLine("plain"); ok {
		t.Error("plain line parsed as a stage")
	}
}
