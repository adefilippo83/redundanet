package main

import (
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/backup"
)

func TestRunningLine(t *testing.T) {
	for name, c := range map[string]struct {
		p    backup.Progress
		want string
	}{
		"counting":                      {backup.Progress{Phase: "counting", TotalFiles: 1200}, "running: counting, 1200 files so far"},
		"no count":                      {backup.Progress{Phase: "scanning", Files: 40, Uploaded: 2500}, "running: scanning, 40 files, 2500 bytes sent"},
		"an agent older than the count": {backup.Progress{Phase: "publishing", Files: 40, Uploaded: 2500}, "running: publishing, 40 files, 2500 bytes sent"},
		"work to send": {backup.Progress{Phase: "scanning", Counted: true, Percent: 42, Files: 310, TotalFiles: 800, Work: 3400, Done: 1200, Uploaded: 900, SecondsLeft: 7500},
			"running: scanning, 42%, 310 of 800 files, 1200 of 3400 bytes, 900 bytes sent, about 2 h 5 min left"},
		"nothing to send": {backup.Progress{Phase: "scanning", Counted: true, Percent: 7, Files: 56, TotalFiles: 800, SecondsLeft: 30},
			"running: scanning, 7%, 56 of 800 files, 0 bytes sent, less than a minute left"},
		"no estimate yet": {backup.Progress{Phase: "scanning", Counted: true, Files: 810, TotalFiles: 800}, "running: scanning, 0%, 810 of 810 files, 0 bytes sent"},
	} {
		if got := runningLine(&c.p); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", name, got, c.want)
		}
	}
}
