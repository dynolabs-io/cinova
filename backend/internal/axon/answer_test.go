package axon

import (
	"reflect"
	"strings"
	"testing"
)

func TestTexts(t *testing.T) {
	got := Texts([]string{"", " \n", "  two\n words ", strings.Repeat("é", 200), "c", "d", "e", "one too many"})
	if want := []string{"two words", strings.Repeat("é", MaxText), "c", "d", "e"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q", got)
	}
}

func TestYears(t *testing.T) {
	for asked, want := range map[[2]int][2]int{
		{0, 0}:         {0, 0},
		{1990, 1999}:   {1990, 1999},
		{1999, 1990}:   {1990, 1999},
		{1999, 0}:      {1999, 0},
		{0, 95}:        {0, 1995},
		{90, 99}:       {1990, 1999},
		{95, 2005}:     {1995, 2005},
		{20, 29}:       {0, 0},
		{-5, 99999}:    {0, 0},
		{1869, 2101}:   {0, 0},
		{1870, 2100}:   {1870, 2100},
		{29, 30}:       {0, 1930},
		{100, 1000}:    {0, 0},
		{2100, 0}:      {2100, 0},
		{1995, 199500}: {1995, 0},
	} {
		first, last := Years(asked[0], asked[1])
		if got := [2]int{first, last}; got != want {
			t.Errorf("%v: %v, want %v", asked, got, want)
		}
	}
}
