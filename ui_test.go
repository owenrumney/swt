package main

import (
	"fmt"
	"testing"
)

func TestWindowFollowsCursor(t *testing.T) {
	var items []item
	for i := range 20 {
		items = append(items, item{path: fmt.Sprintf("/wt%d", i), branch: fmt.Sprintf("b%d", i)})
	}
	m := newModel("/", items)
	m.height = 10 // 10 - footerLines - 2 = 5 visible rows
	rows := m.rows()

	start, end := m.window(rows)
	if start != 0 || end != 5 {
		t.Fatalf("initial window = [%d,%d), want [0,5)", start, end)
	}

	m.cursor = 10 // row index 11, since row 0 is the header
	m.offset, _ = m.window(rows)
	if start, end := m.window(rows); start != 7 || end != 12 {
		t.Errorf("after moving down: window = [%d,%d), want [7,12)", start, end)
	}

	m.cursor = 2 // row 3, above the current offset
	m.offset, _ = m.window(rows)
	if start, end := m.window(rows); start != 3 || end != 8 {
		t.Errorf("after moving up: window = [%d,%d), want [3,8)", start, end)
	}

	m.cursor = 19
	m.offset, _ = m.window(rows)
	if start, end := m.window(rows); end != len(rows) || start != len(rows)-5 {
		t.Errorf("at the end: window = [%d,%d), want [%d,%d)", start, end, len(rows)-5, len(rows))
	}
}

func TestWindowNoHeightShowsEverything(t *testing.T) {
	m := newModel("/", []item{{path: "/a", branch: "a"}, {path: "/b", branch: "b"}})
	rows := m.rows()
	if start, end := m.window(rows); start != 0 || end != len(rows) {
		t.Errorf("window = [%d,%d), want [0,%d)", start, end, len(rows))
	}
}
