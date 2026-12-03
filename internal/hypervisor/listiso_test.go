package hypervisor

import (
	"reflect"
	"testing"
)

func TestSortedISONames(t *testing.T) {
	got := sortedISONames([]string{"b.ISO", "notes.txt", " a.iso", "", "b.ISO", "c.img"})
	if want := []string{"a.iso", "b.ISO"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
