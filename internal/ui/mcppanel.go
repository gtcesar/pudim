package ui

import (
	"encoding/json"
	"fmt"

	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/permissions"
)

// mcpPanel is the bottom tab where the user sees and sets what MCP clients
// may do in this project, and reads what they did. It edits the same store
// the MCP server enforces; nothing here is a second source of truth.
type mcpPanel struct {
	w      *window
	widget *gtk.Box
	root   string // the workspace's key in the store and the log
	store  *permissions.Store
	log    *permissions.Log

	choices map[permissions.Class]*gtk.DropDown
	policy  permissions.Policy
	status  *gtk.Label
	list    *gtk.ListBox
	entries []permissions.Entry
	// syncing is set while the dropdowns are being filled from the store,
	// so that doing so is not mistaken for the user choosing.
	syncing bool
}

var decisions = []permissions.Decision{permissions.Allow, permissions.Ask, permissions.Deny}

const mcpLogRows = 200

func newMCPPanel(w *window) *mcpPanel {
	m := &mcpPanel{w: w, choices: map[permissions.Class]*gtk.DropDown{}}

	// A flow box, so that the classes take a second line where the
	// window is too narrow for one: nine of them do not fit in most.
	rules := gtk.NewFlowBox()
	rules.SetSelectionMode(gtk.SelectionNone)
	rules.SetMinChildrenPerLine(3)
	rules.SetMaxChildrenPerLine(uint(len(permissions.Classes)))
	rules.SetColumnSpacing(12)
	rules.SetRowSpacing(4)
	rules.AddCSSClass("pudim-flow")
	for _, class := range permissions.Classes {
		label := gtk.NewLabel(string(class))
		drop := gtk.NewDropDownFromStrings([]string{"allow", "ask", "deny"})
		drop.SetTooltipText("Whether MCP clients may " + permissions.Describe(class))
		drop.NotifyProperty("selected", func() { m.chosen(class) })
		m.choices[class] = drop
		label.SetHExpand(true)
		label.SetXAlign(1)
		pair := gtk.NewBox(gtk.OrientationHorizontal, 4)
		pair.Append(label)
		pair.Append(drop)
		rules.Insert(pair, -1)
	}
	// Children of a flow box take the focus by default, which would put
	// an extra stop before every dropdown.
	for child := rules.FirstChild(); child != nil; child = gtk.BaseWidget(child).NextSibling() {
		gtk.BaseWidget(child).SetFocusable(false)
	}
	state := gtk.NewBox(gtk.OrientationHorizontal, 8)
	state.Append(iconButton("refresh-cw", "Reload permissions and activity", m.reload))
	m.status = gtk.NewLabel("")
	m.status.SetXAlign(0)
	m.status.SetHExpand(true)
	m.status.SetEllipsize(pango.EllipsizeEnd)
	m.status.AddCSSClass("dim-label")
	state.Append(m.status)

	m.list = gtk.NewListBox()
	m.list.SetSelectionMode(gtk.SelectionNone)
	scroll := gtk.NewScrolledWindow()
	scroll.SetVExpand(true)
	scroll.SetChild(m.list)

	m.widget = gtk.NewBox(gtk.OrientationVertical, 6)
	m.widget.SetMarginTop(6)
	m.widget.SetMarginStart(6)
	m.widget.SetMarginEnd(6)
	m.widget.Append(rules)
	m.widget.Append(state)
	m.widget.Append(scroll)

	var err error
	if m.root, err = permissions.WorkspaceKey(w.root); err == nil {
		m.store, m.log, err = permissions.Open()
	}
	if err != nil {
		m.disable("MCP settings are unavailable: " + err.Error())
	}
	return m
}

func (m *mcpPanel) disable(why string) {
	for _, drop := range m.choices {
		drop.SetSensitive(false)
	}
	m.status.SetText(why)
	m.status.SetTooltipText(why)
}

// reload reads the store and the log again. Both are small local files, so
// this stays on the main thread.
func (m *mcpPanel) reload() {
	if m.store == nil {
		return
	}
	policy, err := m.store.Load(m.root)
	if err != nil {
		// The server refuses everything in this state; say so rather
		// than show settings that are not in force.
		m.disable("Permission settings cannot be read, so MCP clients are refused: " + err.Error())
		return
	}
	m.policy = policy
	m.syncing = true
	for class, drop := range m.choices {
		drop.SetSensitive(true)
		for i, d := range decisions {
			if policy.For(class) == d {
				drop.SetSelected(uint(i))
			}
		}
	}
	m.syncing = false

	entries, err := m.log.Tail(mcpLogRows, m.root)
	if err != nil {
		m.status.SetText("Cannot read the activity log: " + err.Error())
		return
	}
	m.entries = entries
	m.list.RemoveAll()
	// Newest first: the call the user is wondering about is the last one.
	for i := len(entries) - 1; i >= 0; i-- {
		m.list.Append(logRow(entries[i]))
	}
	switch len(entries) {
	case 0:
		m.status.SetText("No MCP calls in this project yet")
	default:
		m.status.SetText(fmt.Sprintf("%d recent call(s), newest first", len(entries)))
	}
	m.status.SetTooltipText("")
}

func logRow(e permissions.Entry) gtk.Widgetter {
	result := e.Status
	if result == "" {
		result = "not run"
	}
	head := gtk.NewLabel(fmt.Sprintf("%s   %s   %s, %s   %s",
		e.Time.Local().Format("2006-01-02 15:04:05"), e.Tool, e.Outcome, result, e.Client))
	head.SetXAlign(0)
	head.SetEllipsize(pango.EllipsizeEnd)

	detail := ""
	if len(e.Params) > 0 {
		if raw, err := json.Marshal(e.Params); err == nil {
			detail = string(raw)
		}
	}
	if e.Error != "" {
		detail += "   " + e.Error
	}
	sub := gtk.NewLabel(detail)
	sub.SetXAlign(0)
	sub.SetEllipsize(pango.EllipsizeEnd)
	sub.SetTooltipText(detail)
	sub.AddCSSClass("dim-label")
	sub.AddCSSClass("caption")

	row := gtk.NewBox(gtk.OrientationVertical, 0)
	row.SetMarginTop(2)
	row.SetMarginBottom(2)
	row.Append(head)
	row.Append(sub)
	return row
}

// chosen runs when a dropdown changes. Letting clients act without asking
// is the one change that can hurt, so it is confirmed first.
func (m *mcpPanel) chosen(class permissions.Class) {
	if m.syncing || m.store == nil {
		return
	}
	d := decisions[m.choices[class].Selected()]
	if d == m.policy.For(class) {
		return
	}
	if d == permissions.Allow && class != permissions.Read {
		choose(&m.w.win.Window, "Let MCP clients "+permissions.Describe(class)+" without asking?",
			"Any MCP client connected to this project will be able to do this with no confirmation. Every call is still recorded here.",
			[]string{"Cancel", "Allow"},
			func(choice int) {
				if choice == 1 {
					m.set(class, d)
				} else {
					m.reload()
				}
			})
		return
	}
	m.set(class, d)
}

func (m *mcpPanel) set(class permissions.Class, d permissions.Decision) {
	if err := m.store.Set(m.root, class, d); err != nil {
		showError(&m.w.win.Window, "Could not save the permission", err)
	}
	m.reload()
}
