package api

import (
	"bytes"
	"strings"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/backup"
	"github.com/adefilippo83/redundanet/agent/internal/jobs"
)

func TestBar(t *testing.T) {
	en := tr("en")
	for name, c := range map[string]struct {
		p       *backup.Progress
		known   bool
		percent int
		text    string
	}{
		"before the run tells anything": {nil, false, 0, "Starting"},
		"starting":                      {&backup.Progress{Phase: "starting"}, false, 0, "Starting"},
		"counting":                      {&backup.Progress{Phase: "counting", TotalFiles: 1200, TotalBytes: 5_000_000}, false, 0, "Counting files: 1200"},
		"an agent older than the count": {&backup.Progress{Phase: "scanning", Files: 40, Uploaded: 2_500_000}, false, 0, "Files checked: 40 · Sent: 2.5 MB"},
		"the count was given up":        {&backup.Progress{Phase: "scanning", Files: 40, Uploaded: 2_500_000, Done: 2_500_000}, false, 0, "Files checked: 40 · Sent: 2.5 MB"},
		"work to send": {&backup.Progress{Phase: "scanning", Counted: true, Percent: 42, Files: 310, TotalFiles: 800, Work: 3_400_000_000, Done: 1_200_000_000}, true, 42,
			"42% · 1.2 GB of 3.4 GB · Files checked: 310 of 800"},
		"with the time left": {&backup.Progress{Phase: "scanning", Counted: true, Percent: 42, Files: 310, TotalFiles: 800, Work: 3_400_000_000, Done: 1_200_000_000, SecondsLeft: 7500}, true, 42,
			"42% · 1.2 GB of 3.4 GB · Files checked: 310 of 800 · About 2 h 5 min left"},
		"nothing to send":        {&backup.Progress{Phase: "scanning", Counted: true, Percent: 7, Files: 56, TotalFiles: 800, SecondsLeft: 20}, true, 7, "7% · Files checked: 56 of 800 · Less than a minute left"},
		"a folder that grew":     {&backup.Progress{Phase: "scanning", Counted: true, Percent: 99, Files: 810, TotalFiles: 800}, true, 99, "99% · Files checked: 810 of 810"},
		"publishing":             {&backup.Progress{Phase: "publishing", Counted: true, Percent: 99, Files: 800, TotalFiles: 800, Work: 1000, Done: 1000}, true, 99, "99% · 1.0 kB of 1.0 kB · Files checked: 800 of 800"},
		"a percentage out of it": {&backup.Progress{Phase: "scanning", Counted: true, Percent: 140, Files: 1, TotalFiles: 1}, true, 100, "100% · Files checked: 1 of 1"},
	} {
		b := en.Bar(c.p)
		if b.Known != c.known || b.Percent != c.percent || b.Text != c.text || b.Label != "Backing up now" {
			t.Errorf("%s: %+v", name, b)
		}
	}
	// Every language words every case, with its own text.
	for _, lang := range Languages {
		l := tr(lang.Code)
		for _, p := range []*backup.Progress{{Phase: "counting", TotalFiles: 3}, {Phase: "scanning", Counted: true, Percent: 5, Files: 1, TotalFiles: 3, Work: 10, Done: 5, SecondsLeft: 4000}} {
			if b := l.Bar(p); strings.Contains(b.Text, "%!") || strings.Contains(b.Text, "run.") {
				t.Errorf("%s: %q", lang.Code, b.Text)
			}
		}
	}
}

func TestLeft(t *testing.T) {
	en := tr("en")
	for seconds, want := range map[int64]string{
		0:           "",
		-5:          "",
		1:           "Less than a minute left",
		59:          "Less than a minute left",
		60:          "About 1 min left",
		89:          "About 1 min left",
		90:          "About 2 min left",
		3569:        "About 59 min left",
		3570:        "About 1 h 0 min left",
		3600:        "About 1 h 0 min left",
		3749:        "About 1 h 0 min left",
		3750:        "About 1 h 5 min left",
		7500:        "About 2 h 5 min left",
		86249:       "About 23 h 55 min left",
		86250:       "More than a day left",
		9 * 86400:   "More than a day left",
		1 << 40:     "More than a day left",
		3 * 3600:    "About 3 h 0 min left",
		10*3600 + 1: "About 10 h 0 min left",
	} {
		if got := en.Left(seconds); got != want {
			t.Errorf("%d s: %q, want %q", seconds, got, want)
		}
	}
}

// The bar has a value on the page once the run has counted its files, on
// the overview and on the set's card, and none before.
func TestTheBarOnThePage(t *testing.T) {
	tmpl, err := parseTemplates()
	if err != nil {
		t.Fatal(err)
	}
	render := func(v view, p *backup.Progress) string {
		t.Helper()
		snap := Snapshot{Jobs: &jobs.Status{Every: "24h0m0s", VerifyEvery: "168h0m0s", CleanupEvery: "168h0m0s",
			Sets: []backup.Set{{Name: "docs", Folders: []string{"/d"}}}, Runs: []jobs.RunStatus{{Set: "docs", Running: true, Progress: p}}}}
		var out bytes.Buffer
		if err := tmpl.ExecuteTemplate(&out, "page", buildPage(snap, v, tr("en"))); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	counted := &backup.Progress{Phase: "scanning", Counted: true, Percent: 42, Files: 310, TotalFiles: 800, Work: 3_400_000_000, Done: 1_200_000_000, SecondsLeft: 600}
	for _, v := range views[:2] {
		page := render(v, counted)
		if !strings.Contains(page, `<progress aria-label="Backing up now" value="42" max="100">42%</progress>`) ||
			!strings.Contains(page, `<p class="muted">42% · 1.2 GB of 3.4 GB · Files checked: 310 of 800 · About 10 min left</p>`) {
			t.Errorf("%s: no bar at 42%% with its line:\n%s", v.Name, page)
		}
		page = render(v, &backup.Progress{Phase: "counting", TotalFiles: 12})
		if !strings.Contains(page, `<progress aria-label="Backing up now"></progress>`) || strings.Contains(page, `max="100"`) ||
			!strings.Contains(page, `<p class="muted">Counting files: 12</p>`) {
			t.Errorf("%s: a value on the bar while the files are counted:\n%s", v.Name, page)
		}
	}
}
