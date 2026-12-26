package webui

import "strings"

// FolderPicker is a folder field. Each app serves Route (the field),
// Route+"/level" (a page of a level) and Route+"/suggest", each with
// ?kind=Kind.
type FolderPicker struct {
	Route, Kind, ID, Name, Label, Blank, Hint string
	// The select beside the field whose change redraws it, if any, and the
	// query parameter that carries Scope, the set of folders it lists.
	ScopeID, Scope, ScopeParam string
	CountWord                  string
	// False when the folders could not be listed: the field is a plain text box.
	Listed      bool
	Unavailable string
	// Shown under a value the folders do not hold yet.
	NewHint string
	Value   string
	Missing bool
	// Whether a folder exists; nil when it cannot be told.
	Held func(path string) bool
}

func (p FolderPicker) WithValue(v string) FolderPicker {
	p.Value = v
	p.Missing = p.Listed && v != "" && p.Held != nil && !p.Held(v)
	return p
}

// FolderEntry is one folder of a level: Count is what it holds, its
// subfolders' included, and Folders how many subfolders it has.
type FolderEntry struct {
	Path    string
	Name    string
	Count   int
	Folders int
}

type FolderPage struct {
	Total, Limit int
	Results      []FolderEntry
}

type FolderRow struct {
	Path, Name     string
	Count          int
	HasSub, Active bool
	// Rendered open: the branch holding the field's folder.
	Sub *FolderLevel
}

type FolderLevel struct {
	Route, Kind, ID, Path        string
	Scope, ScopeParam, CountWord string
	Rows                         []FolderRow
	More, Left                   int
}

func FolderRowOf(f FolderEntry, value string) FolderRow {
	return FolderRow{Path: f.Path, Name: f.Name, Count: f.Count, HasSub: f.Folders > 0, Active: f.Path == value}
}

// The branch leading to value opens, and its row always joins the first
// page, so later pages leave it out.
func (p FolderPicker) FolderLevelOf(read func(path string, page int) (FolderPage, error), path string, page int, value string) (*FolderLevel, error) {
	fp, err := read(path, page)
	if err != nil {
		return nil, err
	}
	lv := &FolderLevel{Route: p.Route, Kind: p.Kind, ID: p.ID, Path: path, Scope: p.Scope, ScopeParam: p.ScopeParam, CountWord: p.CountWord}
	next := nextFolder(path, value)
	seen := false
	for _, row := range fp.Results {
		if row.Path == next {
			seen = true
			if page > 1 {
				continue
			}
		}
		lv.Rows = append(lv.Rows, FolderRowOf(row, value))
	}
	left := fp.Total - (page-1)*fp.Limit - len(fp.Results)
	if next != "" && !seen {
		if row, at, ok := locateFolder(read, path, next, fp); ok && (page == 1 || at > page) {
			if page == 1 {
				lv.Rows = append(lv.Rows, FolderRowOf(row, value))
			}
			left--
		}
	}
	if left > 0 {
		lv.More, lv.Left = page+1, left
	}
	for i := range lv.Rows {
		row := &lv.Rows[i]
		if row.HasSub && row.Path == next && value != next {
			row.Sub, _ = p.FolderLevelOf(read, row.Path, 1, value)
		}
	}
	return lv, nil
}

func nextFolder(path, value string) string {
	rest, ok := strings.CutPrefix(value, path+"/")
	if path == "" {
		rest, ok = value, true
	}
	if !ok {
		return ""
	}
	seg, _, _ := strings.Cut(rest, "/")
	if seg == "" {
		return ""
	}
	return strings.TrimPrefix(path+"/"+seg, "/")
}

// A level is listed in byte order of path, so halving the pages finds
// child's page and row in a few reads however wide the level.
func locateFolder(read func(path string, page int) (FolderPage, error), parent, child string, at FolderPage) (FolderEntry, int, bool) {
	lo, hi := 1, (at.Total+at.Limit-1)/max(at.Limit, 1)
	for lo <= hi {
		mid := (lo + hi) / 2
		fp, err := read(parent, mid)
		if err != nil || len(fp.Results) == 0 {
			break
		}
		switch first, last := fp.Results[0].Path, fp.Results[len(fp.Results)-1].Path; {
		case child < first:
			hi = mid - 1
		case child > last:
			lo = mid + 1
		default:
			for _, row := range fp.Results {
				if row.Path == child {
					return row, mid, true
				}
			}
			return FolderEntry{}, 0, false
		}
	}
	return FolderEntry{}, 0, false
}
