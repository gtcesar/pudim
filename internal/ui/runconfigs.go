package ui

import (
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/product"
	"github.com/gtcesar/pudim/internal/runconfig"
)

// runEntry is one choice in the toolbar's run dropdown: a saved
// configuration, or a main package run with no arguments.
type runEntry struct {
	label  string
	config *runconfig.Config // nil for a bare package
	pkg    string
}

// rebuildEntries fills the dropdown from the saved configurations and the
// project's main packages, keeping the current choice when it still exists.
func (p *runPanel) rebuildEntries() {
	previous := ""
	if e, ok := p.selectedEntry(); ok {
		previous = e.label
	}
	p.entries = p.entries[:0]
	for i := range p.configs {
		c := &p.configs[i]
		p.entries = append(p.entries, runEntry{label: c.Name, config: c, pkg: c.Package})
	}
	for _, pkg := range p.pkgs {
		p.entries = append(p.entries, runEntry{label: pkg, pkg: pkg})
	}
	labels := make([]string, len(p.entries))
	for i, e := range p.entries {
		labels[i] = e.label
		// "." is how Go names the package at the project's root, which
		// tells a reader nothing: show the folder it is.
		if e.config == nil && e.pkg == "." {
			labels[i] = filepath.Base(p.w.root)
		}
	}
	p.pkgDrop.SetModel(gtk.NewStringList(labels))
	p.selectEntry(previous)
}

func (p *runPanel) selectedEntry() (runEntry, bool) {
	if i := int(p.pkgDrop.Selected()); i >= 0 && i < len(p.entries) {
		return p.entries[i], true
	}
	return runEntry{}, false
}

func (p *runPanel) selectEntry(label string) bool {
	for i, e := range p.entries {
		if e.label == label {
			p.pkgDrop.SetSelected(uint(i))
			return true
		}
	}
	return false
}

// loadConfigs reads the saved configurations. The files are small and
// local, so this stays on the main thread.
func (p *runPanel) loadConfigs() {
	configs, err := runconfig.Load(p.w.root)
	if err != nil {
		p.setNotice("Run configurations: " + err.Error())
		configs = nil
	}
	p.configs = configs
	p.rebuildEntries()
}

// saveConfig stores c, replacing the configuration called original, or
// adding it when original is empty.
func (p *runPanel) saveConfig(original string, c runconfig.Config) error {
	configs := append([]runconfig.Config{}, p.configs...)
	replaced := false
	for i := range configs {
		if configs[i].Name == original && original != "" {
			configs[i], replaced = c, true
		}
	}
	if !replaced {
		configs = append(configs, c)
	}
	if err := runconfig.Save(p.w.root, configs); err != nil {
		return err
	}
	p.loadConfigs()
	p.selectEntry(c.Name)
	return nil
}

func (p *runPanel) deleteConfig(name string) error {
	var configs []runconfig.Config
	for _, c := range p.configs {
		if c.Name != name {
			configs = append(configs, c)
		}
	}
	if err := runconfig.Save(p.w.root, configs); err != nil {
		return err
	}
	p.loadConfigs()
	return nil
}

// parseEnv reads one KEY=VALUE per line. Blank lines and lines starting
// with # are ignored. The value is everything after the first "=",
// unquoted and unexpanded.
func parseEnv(text string) (map[string]string, error) {
	env := map[string]string{}
	for n, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if trimmed := strings.TrimSpace(line); trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("line %d: expected NAME=value", n+1)
		}
		env[strings.TrimSpace(key)] = value
	}
	return env, nil
}

func formatEnv(env map[string]string) string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + env[k] + "\n")
	}
	return b.String()
}

// editConfig opens the dialog for the selected entry. A bare package
// becomes a new configuration when saved.
func (p *runPanel) editConfig() {
	entry, ok := p.selectedEntry()
	if !ok {
		return
	}
	original := ""
	c := runconfig.Config{Package: entry.pkg}
	if entry.config != nil {
		c, original = *entry.config, entry.config.Name
	} else if c.Name = path.Base(entry.pkg); c.Name == "." {
		c.Name = "main"
	}

	dlg := gtk.NewWindow()
	dlg.SetTransientFor(&p.w.win.Window)
	dlg.SetModal(true)
	dlg.SetTitle("Run configuration")
	dlg.SetDefaultSize(520, -1)

	grid := gtk.NewGrid()
	grid.SetRowSpacing(8)
	grid.SetColumnSpacing(10)
	row := 0
	field := func(label string, w gtk.Widgetter) {
		l := gtk.NewLabel(label)
		l.SetXAlign(1)
		l.SetVAlign(gtk.AlignStart)
		l.AddCSSClass("dim-label")
		grid.Attach(l, 0, row, 1, 1)
		grid.Attach(w, 1, row, 1, 1)
		row++
	}
	name := gtk.NewEntry()
	name.SetText(c.Name)
	name.SetHExpand(true)
	field("Name", name)

	pkgs := append([]string{}, p.pkgs...)
	if c.Package != "" && !contains(pkgs, c.Package) {
		pkgs = append(pkgs, c.Package)
	}
	pkgDrop := gtk.NewDropDownFromStrings(pkgs)
	for i, pkg := range pkgs {
		if pkg == c.Package {
			pkgDrop.SetSelected(uint(i))
		}
	}
	field("Package", pkgDrop)

	args := gtk.NewEntry()
	args.SetText(runconfig.JoinArgs(c.Args))
	args.SetPlaceholderText(`--port 8080 "two words"`)
	field("Arguments", args)

	workDir := gtk.NewEntry()
	workDir.SetText(c.WorkDir)
	workDir.SetPlaceholderText("project root")
	field("Working dir", workDir)

	env := gtk.NewTextView()
	env.SetMonospace(true)
	env.SetAcceptsTab(false)
	env.SetLeftMargin(6)
	env.SetTopMargin(4)
	env.Buffer().SetText(formatEnv(c.Env))
	envScroll := gtk.NewScrolledWindow()
	envScroll.SetMinContentHeight(110)
	envScroll.SetChild(env)
	envFrame := gtk.NewFrame("")
	envFrame.SetLabelWidget(nil)
	envFrame.SetChild(envScroll)
	field("Environment", envFrame)

	note := gtk.NewLabel("One NAME=value per line. Values stay on this computer, in " + product.ProjectDir + "/local; only the names are saved with the project.")
	note.SetXAlign(0)
	note.SetWrap(true)
	note.SetMaxWidthChars(60)
	note.AddCSSClass("caption")
	note.AddCSSClass("dim-label")
	failure := gtk.NewLabel("")
	failure.SetXAlign(0)
	failure.SetWrap(true)
	failure.SetMaxWidthChars(60)
	failure.AddCSSClass("error")

	save := gtk.NewButtonWithLabel("Save")
	save.AddCSSClass("suggested-action")
	save.ConnectClicked(func() {
		next := runconfig.Config{Name: strings.TrimSpace(name.Text()), WorkDir: strings.TrimSpace(workDir.Text())}
		if i := int(pkgDrop.Selected()); i >= 0 && i < len(pkgs) {
			next.Package = pkgs[i]
		}
		var err error
		if next.Args, err = runconfig.SplitArgs(args.Text()); err == nil {
			buf := env.Buffer()
			next.Env, err = parseEnv(buf.Text(buf.StartIter(), buf.EndIter(), false))
		}
		if err == nil {
			if _, taken := runconfig.Find(p.configs, next.Name); taken && next.Name != original {
				err = fmt.Errorf("there is already a configuration called %q", next.Name)
			}
		}
		if err == nil {
			err = p.saveConfig(original, next)
		}
		if err != nil {
			failure.SetText(err.Error())
			return
		}
		dlg.Close()
	})
	cancel := gtk.NewButtonWithLabel("Cancel")
	cancel.ConnectClicked(dlg.Close)
	buttons := gtk.NewBox(gtk.OrientationHorizontal, 8)
	if original != "" {
		del := gtk.NewButtonWithLabel("Delete")
		del.AddCSSClass("destructive-action")
		del.ConnectClicked(func() {
			if err := p.deleteConfig(original); err != nil {
				failure.SetText(err.Error())
				return
			}
			dlg.Close()
		})
		buttons.Append(del)
	}
	spacer := gtk.NewBox(gtk.OrientationHorizontal, 0)
	spacer.SetHExpand(true)
	buttons.Append(spacer)
	buttons.Append(cancel)
	buttons.Append(save)

	box := gtk.NewBox(gtk.OrientationVertical, 12)
	box.SetMarginTop(18)
	box.SetMarginBottom(14)
	box.SetMarginStart(18)
	box.SetMarginEnd(18)
	box.Append(grid)
	box.Append(note)
	box.Append(failure)
	box.Append(buttons)
	dlg.SetChild(box)
	dlg.Present()
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
