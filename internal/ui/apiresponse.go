package ui

import (
	"context"
	"fmt"
	"mime"
	"os"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	gtksource "github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/apiclient"
)

// apiShowLimit is how much of a text body is put in the view. A text
// view with tens of megabytes in it stops the window; the whole body is
// still what Save writes.
const apiShowLimit = 2 << 20

// apiResponse is the lower half of a request tab.
type apiResponse struct {
	a      *apiPanel
	widget *gtk.Box

	status, timing, note *gtk.Label
	pages                *gtk.Stack // "message", "response"
	message, detail      *gtk.Label
	spinner              *gtk.Spinner
	// live is where a message is typed while a WebSocket is open;
	// onLive takes it, and is nil when none is.
	live      *gtk.Box
	liveEntry *gtk.Entry
	onLive    func(string)

	raw     *gtk.ToggleButton
	bodies  *gtk.Stack // "text", "image", "binary"
	buf     *gtksource.Buffer
	view    *gtksource.View
	picture *gtk.Picture
	binary  *gtk.Label
	headers *gtk.TextView

	find     *gtk.SearchEntry
	count    *gtk.Label
	settings *gtksource.SearchSettings
	search   *gtksource.SearchContext

	// tests lists how the request's checks went; testsTab is its tab.
	tests    *gtk.Box
	testsTab *gtk.Label
	testRows []gtk.Widgetter
	checks   []apiclient.CheckResult

	// res is the response on show, kind how its body is shown.
	res  *apiclient.Response
	kind string
}

func newAPIResponse(a *apiPanel) *apiResponse {
	r := &apiResponse{a: a}

	r.status = gtk.NewLabel("")
	r.status.AddCSSClass("pudim-http")
	r.timing = gtk.NewLabel("")
	r.timing.AddCSSClass("dim-label")
	r.note = gtk.NewLabel("")
	r.note.AddCSSClass("dim-label")
	r.raw = gtk.NewToggleButtonWithLabel("Raw")
	r.raw.SetTooltipText("Show the body as it came, without laying it out")
	r.raw.ConnectToggled(r.showBody)
	r.find = gtk.NewSearchEntry()
	r.find.SetPlaceholderText("Find in the response")
	r.find.SetObjectProperty("width-chars", 18)
	r.count = gtk.NewLabel("")
	r.count.AddCSSClass("dim-label")
	r.settings = gtksource.NewSearchSettings()
	r.settings.SetWrapAround(true)
	r.find.ConnectSearchChanged(func() {
		r.settings.SetSearchText(r.find.Text())
		r.updateCount()
	})
	r.find.ConnectActivate(r.findNext)

	space := gtk.NewBox(gtk.OrientationHorizontal, 0)
	space.SetHExpand(true)
	bar := gtk.NewBox(gtk.OrientationHorizontal, 8)
	bar.AddCSSClass("pudim-api-bar")
	bar.Append(r.status)
	bar.Append(r.timing)
	bar.Append(r.note)
	bar.Append(space)
	bar.Append(r.count)
	bar.Append(r.find)
	bar.Append(r.raw)
	bar.Append(iconButton("copy", "Copy the body", r.copy))
	bar.Append(iconButton("download", "Save the body to a file", r.saveAs))

	r.buf = gtksource.NewBuffer(nil)
	if scheme := gtksource.StyleSchemeManagerGetDefault().Scheme(a.w.theme); scheme != nil {
		r.buf.SetStyleScheme(scheme)
	}
	r.search = gtksource.NewSearchContext(r.buf, r.settings)
	r.search.SetHighlight(true)
	r.view = gtksource.NewViewWithBuffer(r.buf)
	r.view.SetMonospace(true)
	r.view.SetEditable(false)
	r.view.SetShowLineNumbers(true)
	r.view.SetWrapMode(gtk.WrapWordChar)
	text := gtk.NewScrolledWindow()
	text.SetChild(r.view)
	r.picture = gtk.NewPicture()
	r.picture.SetCanShrink(true)
	r.binary = gtk.NewLabel("")
	r.binary.AddCSSClass("dim-label")
	r.bodies = gtk.NewStack()
	r.bodies.AddNamed(text, "text")
	r.bodies.AddNamed(r.picture, "image")
	r.bodies.AddNamed(r.binary, "binary")

	r.headers = gtk.NewTextView()
	r.headers.SetMonospace(true)
	r.headers.SetEditable(false)
	r.headers.SetWrapMode(gtk.WrapWordChar)
	r.headers.SetLeftMargin(10)
	r.headers.SetTopMargin(8)
	headScroll := gtk.NewScrolledWindow()
	headScroll.SetChild(r.headers)

	tabs := gtk.NewNotebook()
	tabs.SetShowBorder(false)
	tabs.SetVExpand(true)
	tabs.AppendPage(r.bodies, gtk.NewLabel("Body"))
	tabs.AppendPage(headScroll, gtk.NewLabel("Headers"))
	r.tests = gtk.NewBox(gtk.OrientationVertical, 0)
	r.tests.SetMarginTop(6)
	testScroll := gtk.NewScrolledWindow()
	testScroll.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	testScroll.SetChild(r.tests)
	r.testsTab = gtk.NewLabel("Tests")
	tabs.AppendPage(testScroll, r.testsTab)
	response := gtk.NewBox(gtk.OrientationVertical, 0)
	response.Append(bar)
	response.Append(tabs)

	r.message = gtk.NewLabel("Send the request to see the response here.")
	r.message.AddCSSClass("pudim-section")
	r.message.SetWrap(true)
	r.detail = gtk.NewLabel("")
	r.detail.AddCSSClass("dim-label")
	r.detail.SetWrap(true)
	r.detail.SetSelectable(true)
	r.detail.SetJustify(gtk.JustifyCenter)
	r.detail.SetMaxWidthChars(80)
	r.spinner = gtk.NewSpinner()
	msg := gtk.NewBox(gtk.OrientationVertical, 8)
	msg.SetVAlign(gtk.AlignCenter)
	msg.SetMarginStart(20)
	msg.SetMarginEnd(20)
	msg.Append(r.spinner)
	msg.Append(r.message)
	msg.Append(r.detail)
	r.liveEntry = gtk.NewEntry()
	r.liveEntry.SetPlaceholderText("A message to send now")
	r.liveEntry.SetHExpand(true)
	r.liveEntry.ConnectActivate(r.sendLive)
	say := gtk.NewButtonWithLabel("Send message")
	say.ConnectClicked(r.sendLive)
	r.live = gtk.NewBox(gtk.OrientationHorizontal, 6)
	r.live.SetHAlign(gtk.AlignCenter)
	r.live.SetSizeRequest(420, -1)
	r.live.Append(r.liveEntry)
	r.live.Append(say)
	r.live.SetVisible(false)
	msg.Append(r.live)

	r.pages = gtk.NewStack()
	r.pages.SetVExpand(true)
	r.pages.AddNamed(msg, "message")
	r.pages.AddNamed(response, "response")
	r.widget = gtk.NewBox(gtk.OrientationVertical, 0)
	r.widget.Append(r.pages)
	return r
}

// startLive shows the line for typing messages to an open WebSocket.
func (r *apiResponse) startLive(send func(string)) {
	r.onLive = send
	r.liveEntry.SetText("")
	r.live.SetVisible(true)
}

func (r *apiResponse) stopLive() {
	r.onLive = nil
	r.live.SetVisible(false)
}

func (r *apiResponse) sendLive() {
	if text := r.liveEntry.Text(); r.onLive != nil && text != "" {
		r.onLive(text)
		r.liveEntry.SetText("")
	}
}

func (r *apiResponse) showMessage(title, detail string, busy bool) {
	r.res = nil
	r.message.SetText(title)
	r.detail.SetText(detail)
	r.spinner.SetVisible(busy)
	if busy {
		r.spinner.Start()
	} else {
		r.spinner.Stop()
	}
	r.pages.SetVisibleChildName("message")
}

func (r *apiResponse) showSending(what string) { r.showMessage("Sending…", what, true) }

func (r *apiResponse) showError(title, detail string) { r.showMessage(title, detail, false) }

// show puts a response on screen.
func (r *apiResponse) show(res *apiclient.Response) {
	r.spinner.Stop()
	r.res = res
	r.kind = apiclient.Kind(res.ContentType(), res.Body)

	r.status.SetText(res.Status)
	for _, class := range []string{"pudim-http-ok", "pudim-http-redirect", "pudim-http-error"} {
		r.status.RemoveCSSClass(class)
	}
	switch {
	case res.StatusCode >= 400:
		r.status.AddCSSClass("pudim-http-error")
	case res.StatusCode >= 300:
		r.status.AddCSSClass("pudim-http-redirect")
	default:
		r.status.AddCSSClass("pudim-http-ok")
	}
	r.timing.SetText(fmt.Sprintf("%s  ·  %s  ·  %s", apiDuration(res.Duration), apiSize(res.Size), res.Proto))
	if res.Ended != "" {
		why := map[string]string{apiclient.EndedClosed: "the server closed the stream", apiclient.EndedTime: "the time to listen ran out",
			apiclient.EndedLimit: "the limit of events was reached", apiclient.EndedCancelled: "stopped here",
			apiclient.EndedSize: "too much arrived"}[res.Ended]
		what := "event(s)"
		if res.StatusCode == 101 {
			what = "message(s)"
			if res.Closed != "" {
				why = "the other side closed it (" + res.Closed + ")"
			}
		}
		r.timing.SetText(fmt.Sprintf("%d %s, %s  ·  %s  ·  %s", len(res.Events), what, why, apiDuration(res.Duration), apiSize(res.Size)))
	}

	var head strings.Builder
	names := make([]string, 0, len(res.Header))
	for name := range res.Header {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		for _, v := range res.Header[name] {
			head.WriteString(name + ": " + v + "\n")
		}
	}
	r.headers.Buffer().SetText(head.String())

	// A new response starts laid out; Raw is a choice about this one.
	if r.raw.Active() {
		r.raw.SetActive(false) // calls showBody
	} else {
		r.showBody()
	}
	r.pages.SetVisibleChildName("response")
}

func (r *apiResponse) showBody() {
	res := r.res
	if res == nil {
		return
	}
	note := ""
	if res.Truncated {
		note = fmt.Sprintf("cut at %s", apiSize(apiclient.MaxResponseBytes))
	}
	textual := r.kind != apiclient.KindImage && r.kind != apiclient.KindBinary
	r.raw.SetSensitive(r.kind == apiclient.KindJSON || r.kind == apiclient.KindXML || len(res.Events) > 0)
	r.find.SetSensitive(textual)

	switch {
	case len(res.Events) > 0 && !r.raw.Active():
		// One event after another, with when it came; Raw shows the
		// stream as the server wrote it.
		var b strings.Builder
		for _, e := range res.Events {
			label := e.Type
			if res.StatusCode == 101 {
				// A WebSocket: which way it went, then what kind.
				label = "← received"
				if e.Sent {
					label = "→ sent"
				}
				if e.Type == "binary" {
					label += " (binary, as base64)"
				}
			}
			fmt.Fprintf(&b, "+%s  %s", apiDuration(msDuration(e.Millis)), label)
			if e.ID != "" {
				b.WriteString("  #" + e.ID)
			}
			data := e.Data
			if pretty, ok := apiclient.Pretty(apiclient.KindJSON, []byte(data)); ok {
				data = strings.TrimRight(pretty, "\n")
			}
			b.WriteString("\n" + data + "\n\n")
			if b.Len() > apiShowLimit {
				note = fmt.Sprintf("showing the first %s; Save writes all of it", apiSize(apiShowLimit))
				break
			}
		}
		r.buf.SetLanguage(nil)
		r.buf.SetText(b.String())
		r.buf.PlaceCursor(r.buf.StartIter())
		r.bodies.SetVisibleChildName("text")
	case len(res.Body) == 0:
		r.binary.SetText("The response has no body.")
		r.bodies.SetVisibleChildName("binary")
	case r.kind == apiclient.KindImage:
		texture, err := gdk.NewTextureFromBytes(glib.NewBytesWithGo(res.Body))
		if err != nil || texture == nil {
			r.binary.SetText("An image this window cannot draw (" + res.ContentType() + "). Save it to a file to open it.")
			r.bodies.SetVisibleChildName("binary")
			break
		}
		r.picture.SetPaintable(texture)
		r.bodies.SetVisibleChildName("image")
	case r.kind == apiclient.KindBinary:
		r.binary.SetText(fmt.Sprintf("%s of %s that is not text. Save it to a file to open it.",
			apiSize(res.Size), orWord(res.ContentType(), "data")))
		r.bodies.SetVisibleChildName("binary")
	default:
		body := res.Body
		if len(body) > apiShowLimit {
			// Cut on a character, not in the middle of one: drop the
			// last one, which may be incomplete.
			body = body[:apiShowLimit]
			for len(body) > 0 && !utf8.RuneStart(body[len(body)-1]) {
				body = body[:len(body)-1]
			}
			if len(body) > 0 {
				body = body[:len(body)-1]
			}
			note = fmt.Sprintf("showing the first %s; Save writes all of it", apiSize(apiShowLimit))
		}
		text := string(body)
		if !r.raw.Active() && len(res.Body) <= apiShowLimit {
			if pretty, ok := apiclient.Pretty(r.kind, body); ok {
				text = pretty
			}
		}
		lang := map[string]string{apiclient.KindJSON: "json", apiclient.KindXML: "xml", apiclient.KindHTML: "html"}[r.kind]
		r.buf.SetLanguage(gtksource.LanguageManagerGetDefault().Language(lang))
		r.buf.SetText(text)
		r.buf.PlaceCursor(r.buf.StartIter())
		r.bodies.SetVisibleChildName("text")
	}
	r.note.SetText(note)
	r.updateCount()
}

// text is what the view shows, laid out or not.
func (r *apiResponse) text() string {
	start, end := r.buf.Bounds()
	return r.buf.Text(start, end, true)
}

// updateCount shows how many times the search text occurs. GtkSourceView
// counts in the background, so the number is asked for again shortly.
func (r *apiResponse) updateCount() {
	query := r.find.Text()
	if query == "" {
		r.count.SetText("")
		return
	}
	tries := 0
	show := func() bool {
		if r.find.Text() != query {
			return true
		}
		n := r.search.OccurrencesCount()
		if n < 0 {
			return false
		}
		if n == 0 {
			r.count.SetText("No matches")
		} else {
			r.count.SetText(fmt.Sprintf("%d found", n))
		}
		return true
	}
	if show() {
		return
	}
	glib.TimeoutAdd(100, func() bool {
		tries++
		return !show() && tries < 30
	})
}

// findNext selects the next occurrence after the cursor.
func (r *apiResponse) findNext() {
	_, from, _ := r.buf.SelectionBounds()
	if from == nil {
		from = r.buf.StartIter()
	}
	start, end, _, ok := r.search.Forward(from)
	if !ok {
		return
	}
	r.buf.SelectRange(start, end)
	r.view.ScrollToIter(start, 0.1, false, 0, 0)
}

func (r *apiResponse) copy() {
	if r.res == nil {
		return
	}
	if r.kind == apiclient.KindImage || r.kind == apiclient.KindBinary {
		r.a.w.run.status.SetText("Only text can be copied; save the body to a file instead")
		return
	}
	// What is on screen when all of it is; otherwise the whole body.
	text := r.text()
	if len(r.res.Body) > apiShowLimit {
		text = string(r.res.Body)
	}
	r.a.w.win.Clipboard().SetText(text)
	r.a.w.run.status.SetText("Response body copied")
}

// saveAs writes the body as the server sent it, all of it.
func (r *apiResponse) saveAs() {
	res := r.res
	if res == nil {
		return
	}
	name := "response"
	if exts, _ := mime.ExtensionsByType(res.ContentType()); len(exts) > 0 {
		name += preferredExt(exts)
	}
	dialog := gtk.NewFileDialog()
	dialog.SetTitle("Save the response body")
	dialog.SetInitialName(name)
	dialog.SetInitialFolder(gio.NewFileForPath(r.a.w.root))
	r.a.w.dialog = dialog
	dialog.Save(context.Background(), &r.a.w.win.Window, func(result gio.AsyncResulter) {
		file, err := dialog.SaveFinish(result)
		if err != nil || file == nil {
			return
		}
		if err := os.WriteFile(file.Path(), res.Body, 0o644); err != nil {
			showError(&r.a.w.win.Window, "Cannot save the response", err)
			return
		}
		r.a.w.run.status.SetText("Response saved to " + file.Path())
		r.a.w.syncWithDisk()
	})
}

// preferredExt picks the extension people expect out of the ones the
// system knows for a type, which come in no useful order.
func preferredExt(exts []string) string {
	for _, want := range []string{".json", ".xml", ".html", ".txt", ".png", ".jpg", ".svg", ".pdf", ".csv"} {
		for _, e := range exts {
			if e == want {
				return e
			}
		}
	}
	return exts[0]
}

func orWord(s, word string) string {
	if s == "" {
		return word
	}
	return s
}

func msDuration(ms int64) time.Duration { return time.Duration(ms) * time.Millisecond }

func apiDuration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%d ms", d.Milliseconds())
	}
	return fmt.Sprintf("%.2f s", d.Seconds())
}

func apiSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}
