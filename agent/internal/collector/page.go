package collector

import (
	"fmt"
	"html/template"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The page's view of a status and of the hub's history: sentences, and
// the few drawings, each an inline SVG the page's one style block colors.
// The page stays one document that loads nothing and runs nothing, so a
// drawing is made here and a number is read off it by its title.

type page struct {
	Status
	// Online and Storage count the storage devices, with or without the
	// client role: a laptop that is closed says nothing about the network.
	Online  int
	Storage int
	Groups  []group
	// Rows is what the page draws beside a storage device, by its key.
	Rows     map[string]deviceRow
	Active   int
	FreeSum  uint64
	TotalSum uint64
	// Verdict is the page's first line: ok when everything stored is fully
	// placed and no storage device that was seen is away, warn when repair
	// is due or running or a storage device is away (a client that is away
	// is a closed laptop), bad when an object is unreadable,
	// beyond repair or in conflict; "" before the hub tracks placement.
	// An object whose shares are still coming in changes none of it: the
	// grid counts it as arriving and as nothing else.
	Verdict string

	// Live is the objects that are not deleted and not still arriving, and
	// Summary what the first card says of them.
	Live    int
	Summary string
	// Margin is the safety tile: the devices most objects can lose, of how
	// many objects that is so, and what the others can.
	Margin, MarginOf, MarginRest string
	Spare                        []spareBox
	// Fresh of WithData members with something stored backed up since
	// yesterday, and Tested had a restore test pass in the last week.
	Fresh, WithData, Tested int
	// Direct and Relayed are the paths the online devices count, each from
	// its own end, and Versions what they run. Carriers is what their
	// channels to this hub run over, Reach how reachable they found
	// themselves, and Through the bytes this hub's relay carried for them.
	Direct, Relayed int
	Versions        string
	Carriers, Reach string
	Through         uint64
	// SharesLine is the objects by how many shares of each are held, and
	// Up how long the hub has been running.
	SharesLine, Up string
	Data           int64 // bytes of data the shares hold
	Hist           histView
}

// spareBox is one figure of the safety card.
type spareBox struct {
	Tone    string // ok, warn, bad, or none when it counts nothing
	Label   string
	Objects int
	Note    string
}

// histView is what the page draws of the hub's history; the zero value is
// a hub with no record yet.
type histView struct {
	Since     string        // the first day on record, as the page writes a day
	Strip     template.HTML // the network day by day
	StripNote string
	Up        string        // how much of the last 30 days the storage devices were on
	UpNote    string        // the same in the tile's words, with how many days it is of
	OnlineFig template.HTML // storage devices online, a day a point
	SpaceFig  template.HTML // space used
	Room      string        // how long the free space lasts at the pace of the last 30 days
	Growth    template.HTML // shares stored
	Events    []eventView
}

type eventView struct {
	When string
	Kind string
	Text string
}

// group is one table of devices on the page: the storage devices, which
// have the columns about their store, or the devices that are clients only.
type group struct {
	Title   string
	Storage bool
	Online  int
	Devices []Device
}

// deviceRow is what the page draws beside a storage device.
type deviceRow struct {
	Strip       template.HTML // its days, when the hub has a record of it
	Up          string        // how much of them it was on
	Used, Total uint64        // bytes of its disk in use, and its size
	ReadBack    string        // how much of what it holds was read back lately
}

func pageData(st Status) page { return pageWith(st, History{}) }

func pageWith(st Status, h History) page {
	p := page{Status: st, Rows: map[string]deviceRow{}}
	if g := st.Grid; g != nil {
		p.Verdict = "ok"
		if g.UnderPlaced > 0 || g.Repair > 0 || g.RepairRunning > 0 || g.RepairBlocked > 0 {
			p.Verdict = "warn"
		}
		for _, d := range st.Devices {
			if stores(d) && (d.State == "recent" || d.State == "down") {
				p.Verdict = "warn"
			}
		}
		if g.Unreadable > 0 || g.BeyondRepair > 0 || g.Conflicts > 0 {
			p.Verdict = "bad"
		}
		p.Live = g.Objects - g.Tombstoned - g.Arriving
		p.safety(g)
		var parts []string
		for _, k := range sortedKeys(g.Copies) {
			parts = append(parts, num(g.Copies[k])+" with "+k)
		}
		if g.Surplus > 0 {
			parts = append(parts, num(g.Surplus)+" with more than they need")
		}
		p.SharesLine = strings.Join(parts, " · ")
	}
	days := map[string][]DeviceDay{}
	for _, d := range h.Devices {
		days[d.Device] = d.Days
	}
	today := st.GeneratedAt.UTC()
	servers, clients := group{Title: "Storage devices", Storage: true}, group{Title: "Client devices"}
	versions, carriers, reach := map[string]int{}, map[string]int{}, map[string]int{}
	for _, d := range st.Devices {
		var row deviceRow
		g := &clients
		if stores(d) {
			g = &servers
			if dd := days[d.Device]; len(dd) > 0 {
				marks, seen, samples := make([]stripDay, 0, pageDays), 0, 0
				by := map[string]DeviceDay{}
				for _, x := range dd {
					by[x.Day] = x
					seen += x.Seen
					samples += x.Samples
				}
				for i := pageDays - 1; i >= 0; i-- {
					day := today.AddDate(0, 0, -i)
					x, ok := by[day.Format("2006-01-02")]
					marks = append(marks, deviceDay(day, x, ok))
				}
				row.Strip = strip(marks, 3, 2, 22, d.Name+", day by day as this hub saw it")
				row.Up = percent(seen, samples)
			}
			if d.FreeBytes != nil && d.TotalBytes != nil && *d.TotalBytes >= *d.FreeBytes {
				row.Used, row.Total = *d.TotalBytes-*d.FreeBytes, *d.TotalBytes
			}
			if d.Checked != nil && d.Shares > 0 {
				row.ReadBack = percent(int(min(*d.Checked, d.Shares)), int(d.Shares))
			}
			p.Rows[d.Device] = row
		}
		g.Devices = append(g.Devices, d)
		if d.State == "online" {
			g.Online++
			p.Direct += d.Direct
			p.Relayed += d.Relayed
			if d.Version != "" {
				versions[d.Version]++
			}
			if d.Carrier != "" {
				carriers[strings.ToUpper(d.Carrier)]++
			}
			if d.Reach != "" {
				reach[d.Reach]++
			}
			p.Through += d.RelayIn + d.RelayOut
		}
		if d.FreeBytes != nil && d.State != "dead" && d.State != "never" {
			p.FreeSum += *d.FreeBytes
			p.TotalSum += *d.TotalBytes
		}
	}
	p.Online, p.Storage = servers.Online, len(servers.Devices)
	for _, g := range []group{servers, clients} {
		if len(g.Devices) > 0 {
			p.Groups = append(p.Groups, g)
		}
	}
	p.Versions = running(versions)
	p.Carriers = tally(carriers, "over ", nil)
	p.Reach = tally(reach, "", []string{"open", "easy", "predictable", "hard"})
	if up, err := time.ParseDuration(st.HubUptime); err == nil {
		p.Up = dur(uint64(up.Seconds()))
	} else {
		p.Up = st.HubUptime
	}
	yesterday, weekAgo := today.AddDate(0, 0, -1).Format("2006-01-02"), today.AddDate(0, 0, -7).Format("2006-01-02")
	for _, m := range st.Members {
		if m.Status == "active" || m.Status == "" {
			p.Active++
		}
		p.Data += m.StoredData
		if m.Objects > 0 {
			p.WithData++
			if m.LastBackup >= yesterday {
				p.Fresh++
			}
		}
		if m.LastVerified != "" && m.LastVerified >= weekAgo {
			p.Tested++
		}
	}
	p.Hist = historyView(st, h, p.FreeSum)
	return p
}

// safety fills what the page says of how many devices the objects can
// lose. A status from a hub that does not count that says nothing of it.
func (p *page) safety(g *Grid) {
	// What is arriving is said after the rest, and is none of it.
	more := ""
	if g.Arriving > 0 {
		more = " " + num(g.Arriving) + " more " + are(g.Arriving) + " arriving."
	}
	if p.Live <= 0 {
		p.Summary = "Nothing is stored yet."
		if g.Arriving > 0 {
			p.Summary += " " + count(g.Arriving, "object") + " " + are(g.Arriving) + " arriving."
		}
		return
	}
	levels := make([]int, 0, len(g.Spare))
	for k := range g.Spare {
		if n, err := strconv.Atoi(k); err == nil {
			levels = append(levels, n)
		}
	}
	sort.Sort(sort.Reverse(sort.IntSlice(levels)))
	then := "Nothing waits for repair."
	switch {
	case g.Unreadable > 0:
		then = count(g.Unreadable, "object") + " cannot be read."
	case g.Repair > 0 || g.RepairRunning > 0 || g.BeyondRepair > 0:
		then = count(g.Repair+g.BeyondRepair, "object") + " " + are(g.Repair+g.BeyondRepair) + " due for repair."
	case g.UnderPlaced > 0:
		then = count(g.UnderPlaced, "object") + " " + are(g.UnderPlaced) + " still being placed."
	}
	then += more
	if len(levels) == 0 {
		p.Summary = count(p.Live, "object") + " stored. " + then
		return
	}
	// The level most objects are at leads; the ones above and below it are
	// said beside it.
	most := levels[0]
	for _, l := range levels {
		if g.Spare[strconv.Itoa(l)] > g.Spare[strconv.Itoa(most)] {
			most = l
		}
	}
	n := g.Spare[strconv.Itoa(most)]
	who := num(n) + " of " + num(p.Live) + " objects"
	if n == p.Live {
		who = "All " + num(p.Live) + " objects"
		if p.Live == 1 {
			who = "The one object stored"
		}
	}
	if most == 0 {
		p.Summary = who + " can be read, with no storage device to lose. " + then
	} else {
		p.Summary = who + " can lose any " + count(most, "storage device") + " and still be read. " + then
	}
	p.Margin = count(most, "device")
	if most == 0 {
		p.Margin = "no device"
	}
	p.MarginOf = strings.ToLower(who[:1]) + who[1:]
	var rest []string
	for _, l := range levels {
		if l != most {
			rest = append(rest, num(g.Spare[strconv.Itoa(l)])+" can lose "+strconv.Itoa(l))
		}
	}
	if g.Unreadable > 0 {
		rest = append(rest, num(g.Unreadable)+" cannot be read")
	}
	p.MarginRest = strings.Join(rest, " · ")
	for _, l := range levels {
		n := g.Spare[strconv.Itoa(l)]
		if n == 0 || l == 0 {
			continue
		}
		p.Spare = append(p.Spare, spareBox{Tone: "ok", Label: "Can lose " + count(l, "device"), Objects: n, Note: part(n, p.Live)})
	}
	none := g.Spare["0"]
	box := spareBox{Tone: "none", Label: "Can lose none", Objects: none, Note: "the next device lost would leave them unreadable"}
	if none > 0 {
		box.Tone = "warn"
	}
	p.Spare = append(p.Spare, box)
	box = spareBox{Tone: "none", Label: "Unreadable", Objects: g.Unreadable, Note: "fewer shares than it takes to read them"}
	if g.Unreadable > 0 {
		box.Tone = "bad"
	}
	p.Spare = append(p.Spare, box)
}

func are(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// part says how much of what is stored n objects are.
func part(n, of int) string {
	switch pc := float64(n) * 100 / float64(max(of, 1)); {
	case n >= of:
		return "everything stored"
	case pc > 99.9:
		return "over 99.9% of what is stored"
	case pc < 0.1:
		return "under 0.1% of what is stored"
	default:
		return fmt.Sprintf("%.1f%% of what is stored", pc)
	}
}

// percent is a part of a whole as a percentage with one decimal, "" of
// nothing.
func percent(part, whole int) string {
	if whole <= 0 {
		return ""
	}
	pc := float64(part) * 100 / float64(whole)
	if pc >= 99.95 && part < whole {
		return "99.9%" // not all of it, so not 100
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", pc), ".0") + "%"
}

// running says what the online devices run: "all 9 run 3.0.93", or the
// versions with how many run each, the most common first.
func running(versions map[string]int) string {
	type vn struct {
		v string
		n int
	}
	var list []vn
	total := 0
	for v, n := range versions {
		list = append(list, vn{v, n})
		total += n
	}
	if total == 0 {
		return ""
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].n != list[j].n {
			return list[i].n > list[j].n
		}
		return list[i].v > list[j].v
	})
	if len(list) == 1 {
		if total == 1 {
			return "the one online device runs " + list[0].v
		}
		return "all " + num(total) + " online devices run " + list[0].v
	}
	var parts []string
	for i, x := range list {
		if i == 3 {
			parts = append(parts, "others")
			break
		}
		parts = append(parts, num(x.n)+" on "+x.v)
	}
	return "of " + num(total) + " online devices: " + strings.Join(parts, ", ")
}

// tally writes counts by name: "5 open, 2 easy". The names in order come
// first and in that order, the others after them by name.
func tally(counts map[string]int, before string, order []string) string {
	var parts []string
	done := map[string]bool{}
	for _, k := range append(append([]string(nil), order...), sortedKeys(counts)...) {
		if counts[k] > 0 && !done[k] {
			parts = append(parts, num(counts[k])+" "+before+k)
		}
		done[k] = true
	}
	return strings.Join(parts, ", ")
}

// num writes a count with its thousands apart: 185,861.
func num(v any) string {
	var n int64
	switch x := v.(type) {
	case int:
		n = int64(x)
	case int64:
		n = x
	case uint64:
		n = int64(x)
	default:
		return fmt.Sprint(v)
	}
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// ---- the history, drawn ----

// stripDay is one day of a strip: full, part, low, or none when there is
// no record of it; Title is what a pointer over it reads.
type stripDay struct {
	State string
	Title string
}

func deviceDay(day time.Time, d DeviceDay, ok bool) stripDay {
	name := day.Format("2 Jan")
	switch {
	case !ok || d.Samples == 0:
		return stripDay{"none", name + ": no record"}
	case d.Seen*100 >= d.Samples*99:
		return stripDay{"full", name + ": online all day"}
	case d.Seen*2 >= d.Samples:
		return stripDay{"part", name + ": away for about " + span(time.Duration(d.Samples-d.Seen)*sampleEvery)}
	}
	return stripDay{"low", name + ": away for about " + span(time.Duration(d.Samples-d.Seen)*sampleEvery)}
}

// netDay is a day of the network: a verdict that held for one sample is
// a census arriving, so it takes two to mark a day.
func netDay(day time.Time, d NetDay, ok bool) stripDay {
	name := day.Format("2 Jan")
	switch {
	case !ok || d.Samples == 0:
		return stripDay{"none", name + ": no record"}
	case d.Bad >= 2:
		return stripDay{"low", name + ": objects needed attention for about " + span(time.Duration(d.Bad)*sampleEvery)}
	case d.Warn+d.Bad >= 2:
		return stripDay{"part", name + ": repairing or waiting for a storage device for about " + span(time.Duration(d.Warn+d.Bad)*sampleEvery)}
	}
	return stripDay{"full", name + ": fully placed all day"}
}

// strip draws days as bars of width w with gap between them, h high. The
// full days are one dashed line, and only a day that was not full is a
// mark of its own: ninety days are a few elements. Days without a record
// that follow each other are one mark however many they are: a hub in
// its first months has a strip of ninety days and a record of few.
func strip(days []stripDay, w, gap, h int, label string) template.HTML {
	total := len(days)*(w+gap) - gap
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="strip" viewBox="0 0 %d %d" width="100%%" height="%d" preserveAspectRatio="none" role="img" aria-label="%s">`, total, h, h, template.HTMLEscapeString(label))
	fmt.Fprintf(&b, `<line class="l-full" x1="0" y1="%g" x2="%d" y2="%g" stroke-width="%d" stroke-dasharray="%d %d"><title>a full day, but for the days marked</title></line>`,
		float64(h)/2, total, float64(h)/2, h, w, gap)
	for i := 0; i < len(days); i++ {
		d := days[i]
		if d.State == "full" {
			continue
		}
		x, width, title := i*(w+gap), w, d.Title
		y, class := h-2, "m-none"
		switch d.State {
		case "part":
			y, class = h*36/100, "m-part"
		case "low":
			y, class = h*68/100, "m-low"
		default:
			last := i
			for last+1 < len(days) && days[last+1].State == d.State {
				last++
			}
			if last > i {
				from, _, _ := strings.Cut(d.Title, ":")
				to, rest, _ := strings.Cut(days[last].Title, ":")
				width, title = (last-i)*(w+gap)+w, from+" to "+to+":"+rest
				i = last
			}
		}
		fmt.Fprintf(&b, `<rect class="m-cover" x="%d" y="0" width="%d" height="%d"/>`, x, width, h)
		fmt.Fprintf(&b, `<rect class="%s" x="%d" y="%d" width="%d" height="%d"><title>%s</title></rect>`, class, x, y, width, h-y, template.HTMLEscapeString(title))
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// spark is a small line of values, the last one marked.
func spark(vals []float64, lo, hi float64, label string) template.HTML {
	if len(vals) < 2 {
		return ""
	}
	const w, h, pad = 200.0, 40.0, 6.0
	if hi <= lo {
		hi = lo + 1
	}
	var pts strings.Builder
	var ex, ey float64
	for i, v := range vals {
		ex = pad + float64(i)*(w-2*pad)/float64(len(vals)-1)
		ey = h - pad - (v-lo)/(hi-lo)*(h-2*pad)
		fmt.Fprintf(&pts, "%.1f,%.1f ", ex, ey)
	}
	return template.HTML(fmt.Sprintf(`<svg class="spark" viewBox="0 0 %g %g" role="img" aria-label="%s"><title>%s</title><polyline class="series" points="%s"/><circle class="dot" cx="%.1f" cy="%.1f" r="4"/></svg>`,
		w, h, template.HTMLEscapeString(label), template.HTMLEscapeString(label), strings.TrimSpace(pts.String()), ex, ey))
}

// growth draws the bytes of shares stored, a day a point, on an axis from
// zero in units of ten that fit.
func growth(days []string, vals []float64) template.HTML {
	if len(vals) < 2 {
		return ""
	}
	const w, h, left, right, top, bottom = 600.0, 230.0, 58.0, 76.0, 14.0, 28.0
	pw, ph := w-left-right, h-top-bottom
	top4 := 0.0
	for _, v := range vals {
		top4 = max(top4, v)
	}
	unit, div := "GB", 1e9
	switch {
	case top4 >= 1e12:
		unit, div = "TB", 1e12
	case top4 < 1e9:
		unit, div = "MB", 1e6
	}
	// The axis ends on a round number at or above the highest value.
	step := 1.0
	for _, s := range []float64{0.25, 0.5, 1, 2.5, 5, 10, 25, 50, 100, 250, 500, 1000} {
		step = s
		if s*4 >= top4/div {
			break
		}
	}
	ymax := step * 4
	X := func(i int) float64 { return left + float64(i)*pw/float64(len(vals)-1) }
	Y := func(v float64) float64 { return top + ph - v/div/ymax*ph }
	last := vals[len(vals)-1]
	label := fmt.Sprintf("Shares stored over %d days, now %s", len(vals), sizeOf(uint64(last), last))
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="chart" viewBox="0 0 %g %g" role="img" aria-label="%s">`, w, h, template.HTMLEscapeString(label))
	for i := 0; i <= 4; i++ {
		v := step * float64(i)
		y := top + ph - float64(i)/4*ph
		class := "grid"
		if i == 0 {
			class = "base"
		}
		fmt.Fprintf(&b, `<line class="%s" x1="%g" y1="%.1f" x2="%g" y2="%.1f"/>`, class, left, y, left+pw, y)
		tick := strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.2f", v), "0"), ".")
		if i == 4 {
			tick += " " + unit // the unit is said once, at the top
		}
		fmt.Fprintf(&b, `<text class="axis" x="%g" y="%.1f" text-anchor="end">%s</text>`, left-8, y+4, tick)
	}
	var line, area strings.Builder
	fmt.Fprintf(&area, "M%.1f,%.1f", X(0), Y(0))
	for i, v := range vals {
		fmt.Fprintf(&line, "%.1f,%.1f ", X(i), Y(v))
		fmt.Fprintf(&area, " L%.1f,%.1f", X(i), Y(v))
	}
	fmt.Fprintf(&area, " L%.1f,%.1f Z", X(len(vals)-1), Y(0))
	fmt.Fprintf(&b, `<path class="wash" d="%s"/><polyline class="series" points="%s"/>`, area.String(), strings.TrimSpace(line.String()))
	fmt.Fprintf(&b, `<circle class="dot" cx="%.1f" cy="%.1f" r="4"/><text class="end" x="%.1f" y="%.1f">%s</text>`,
		X(len(vals)-1), Y(last), X(len(vals)-1)+10, Y(last)+4, sizeOf(uint64(last), last))
	// The first day, the last, and one between when there is room.
	marks := []int{0, len(vals) - 1}
	if len(vals) >= 30 {
		marks = []int{0, len(vals) / 2, len(vals) - 1}
	}
	for n, i := range marks {
		anchor, text := "middle", days[i]
		if n == 0 {
			anchor = "start"
		}
		if i == len(vals)-1 {
			anchor, text = "end", "today"
		}
		fmt.Fprintf(&b, `<text class="axis" x="%.1f" y="%g" text-anchor="%s">%s</text>`, X(i), h-8, anchor, template.HTMLEscapeString(text))
	}
	// A wide target for every day, so a pointer anywhere over the plot is
	// told that day's number.
	for i, v := range vals {
		fmt.Fprintf(&b, `<rect class="hit" x="%.1f" y="%g" width="%.1f" height="%g"><title>%s: %s of shares</title></rect>`,
			X(i)-pw/float64(len(vals)-1)/2, top, pw/float64(len(vals)-1), ph, template.HTMLEscapeString(days[i]), sizeOf(uint64(v), v))
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// dots draws the last eight weeks of a member's restore tests from its
// streak: the weeks in a row, counting back from this one, with a test
// that passed.
func dots(streak int) template.HTML {
	const weeks = 8
	label := "no restore test passed this week"
	if streak > 0 {
		label = fmt.Sprintf("a restore test passed in each of the last %d weeks", streak)
		if streak == 1 {
			label = "a restore test passed this week"
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="dots" viewBox="0 0 %d 12" width="%d" height="12" role="img" aria-label="%s"><title>%s</title>`, weeks*16-4, weeks*16-4, label, label)
	for i := 0; i < weeks; i++ {
		class := "d-off"
		if i >= weeks-streak {
			class = "d-on"
		}
		fmt.Fprintf(&b, `<circle class="%s" cx="%d" cy="6" r="5"/>`, class, i*16+6)
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// historyView is what the page draws of a history; free is the storage
// devices' free space now.
func historyView(st Status, h History, free uint64) histView {
	var v histView
	if len(h.Days) == 0 {
		return v
	}
	today := st.GeneratedAt.UTC()
	if t, err := time.Parse("2006-01-02", h.Since); err == nil {
		v.Since = t.Format("2 Jan 2006")
	}
	by := map[string]NetDay{}
	for _, d := range h.Days {
		by[d.Day] = d
	}
	marks := make([]stripDay, 0, pageDays)
	full, known := 0, 0
	for i := pageDays - 1; i >= 0; i-- {
		day := today.AddDate(0, 0, -i)
		d, ok := by[day.Format("2006-01-02")]
		m := netDay(day, d, ok)
		if m.State != "none" {
			known++
			if m.State == "full" {
				full++
			}
		}
		marks = append(marks, m)
	}
	v.Strip = strip(marks, 4, 2, 30, "The network day by day, as this hub saw it")
	v.StripNote = fmt.Sprintf("fully placed on %d of %d %s on record", full, known, plural(known, "day"))
	// The last thirty days: how much the storage devices were on, and the
	// two small lines.
	var online, space, stored []float64
	var names []string
	seen, samples := 0, 0
	top := 0.0
	for i := 29; i >= 0; i-- {
		d, ok := by[today.AddDate(0, 0, -i).Format("2006-01-02")]
		if !ok || d.Samples == 0 {
			continue
		}
		online = append(online, float64(d.Online)/float64(d.Samples))
		top = max(top, float64(d.Storage))
		if d.Total >= d.Free {
			space = append(space, float64(d.Total-d.Free))
		}
	}
	for _, d := range h.Devices {
		for _, x := range d.Days {
			if t, err := time.Parse("2006-01-02", x.Day); err == nil && today.Sub(t) < 30*24*time.Hour {
				seen += x.Seen
				samples += x.Samples
			}
		}
	}
	v.Up = percent(seen, samples)
	if v.Up != "" {
		// A record younger than thirty days says how many days it has.
		if n := len(online); n >= 30 {
			v.UpNote = v.Up + " of the time over 30 days"
		} else {
			v.UpNote = fmt.Sprintf("%s of the time over %d %s on record", v.Up, n, plural(n, "day"))
		}
	}
	if len(online) >= 2 {
		v.OnlineFig = spark(online, min(top-2, floor(online)), top+0.2, fmt.Sprintf("Storage devices online over the last %d days on record", len(online)))
	}
	if len(space) >= 2 {
		v.SpaceFig = spark(space, floor(space), ceil(space), fmt.Sprintf("Space in use over the last %d days on record", len(space)))
	}
	for i := pageDays - 1; i >= 0; i-- {
		day := today.AddDate(0, 0, -i)
		if d, ok := by[day.Format("2006-01-02")]; ok && d.Samples > 0 {
			stored = append(stored, float64(d.Bytes))
			names = append(names, day.Format("2 Jan"))
		}
	}
	v.Growth = growth(names, stored)
	v.Room = room(h.Days, today, free)
	for i, e := range h.Events {
		if i == 12 {
			break
		}
		ev := eventView{Kind: e.Kind, Text: e.Text, When: e.At}
		if t, err := time.Parse("2006-01-02T15:04Z", e.At); err == nil {
			ev.When = t.Format("2 Jan, 15:04") + " UTC"
		} else if t, err := time.Parse("2006-01-02", e.At); err == nil {
			ev.When = t.Format("2 Jan")
		}
		v.Events = append(v.Events, ev)
	}
	return v
}

func floor(vals []float64) float64 {
	lo := vals[0]
	for _, v := range vals {
		lo = min(lo, v)
	}
	return lo
}

func ceil(vals []float64) float64 {
	hi := vals[0]
	for _, v := range vals {
		hi = max(hi, v)
	}
	return hi
}

// room says how long the free space lasts at the pace the shares grew at
// over the last thirty days: "" with under two weeks of record, or when
// they did not grow.
func room(days []NetDay, today time.Time, free uint64) string {
	var first, last *NetDay
	for i := range days {
		t, err := time.Parse("2006-01-02", days[i].Day)
		if err != nil || days[i].Samples == 0 || today.Sub(t) > 31*24*time.Hour {
			continue
		}
		if first == nil {
			first = &days[i]
		}
		last = &days[i]
	}
	if first == nil || last == first {
		return ""
	}
	a, _ := time.Parse("2006-01-02", first.Day)
	b, _ := time.Parse("2006-01-02", last.Day)
	span := b.Sub(a).Hours() / 24
	if span < 14 || last.Bytes <= first.Bytes || free == 0 {
		return ""
	}
	months := float64(free) / (float64(last.Bytes-first.Bytes) / span) / 30.4
	switch {
	case months >= 60:
		return "years of room at the pace of the last month"
	case months >= 2:
		return fmt.Sprintf("about %d months of room at the pace of the last month", int(months))
	case months >= 0.5:
		return fmt.Sprintf("about %d weeks of room at the pace of the last month", int(months*4.3))
	}
	return "under two weeks of room at the pace of the last month"
}
