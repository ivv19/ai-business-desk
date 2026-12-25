package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestCheckedInReplay(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"../../evals/intake-cases.json"}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
}

func TestReplayReportsFailedCaseWithoutPrintingInput(t *testing.T) {
	var out bytes.Buffer
	cases := `[{"id":"wrong-rule","input":{"status":"new","scenario":"fictional contact information"},"expected":{"route":"deliver"}}]`
	if err := replay(strings.NewReader(cases), &out); err == nil {
		t.Fatal("invalid expectation must fail")
	}
	report := out.String()
	if !strings.Contains(report, "FAIL wrong-rule") || strings.Contains(report, "fictional contact information") {
		t.Fatalf("unexpected report: %s", report)
	}
}
