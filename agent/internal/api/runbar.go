package api

import "github.com/adefilippo83/redundanet/agent/internal/backup"

// runBar is a backup in progress as the page shows it: a bar, with a
// value once the run has counted its files, and a line under it.
type runBar struct {
	Label   string // what the bar is, for a screen reader
	Known   bool   // the bar has a value; without one it only shows that the run is going
	Percent int
	Text    string
}

// Bar words a run's progress. A run that could not count its files, and
// a run on a device whose agent is older than the count, has no value:
// its line says what the agent always said, the files checked and the
// bytes sent.
func (l tr) Bar(p *backup.Progress) runBar {
	b := runBar{Label: l.T("hero.running.title"), Text: l.T("run.starting")}
	switch {
	case p == nil || p.Phase == "" || p.Phase == "starting":
	case p.Phase == "counting":
		b.Text = l.T("run.counting", p.TotalFiles)
	case !p.Counted:
		b.Text = l.T("run.progress", p.Files, l.Bytes(p.Uploaded))
	default:
		b.Known, b.Percent = true, min(max(p.Percent, 0), 100)
		// The count is taken before the run: a folder that grew meanwhile
		// is not shown as more files checked than there are.
		files := max(p.TotalFiles, p.Files)
		if p.Work > 0 {
			b.Text = l.T("run.measured", b.Percent, l.Bytes(min(p.Done, p.Work)), l.Bytes(p.Work), p.Files, files)
		} else {
			b.Text = l.T("run.measured.files", b.Percent, p.Files, files)
		}
		if left := l.Left(p.SecondsLeft); left != "" {
			b.Text += " · " + left
		}
	}
	return b
}

// TimeLeft is Left in English, for the command line.
func TimeLeft(seconds int64) string { return tr("en").Left(seconds) }

// Left words the time a run still takes, coarsely, because it is an
// estimate: whole minutes under an hour, five minutes above. Empty when
// there is no estimate.
func (l tr) Left(seconds int64) string {
	switch {
	case seconds <= 0:
		return ""
	case seconds < 60:
		return l.T("run.left.soon")
	case seconds < 3600-30:
		return l.T("run.left.minutes", (seconds+30)/60)
	case seconds < 24*3600-150:
		minutes := (seconds + 150) / 300 * 5
		return l.T("run.left.hours", minutes/60, minutes%60)
	}
	return l.T("run.left.long")
}
