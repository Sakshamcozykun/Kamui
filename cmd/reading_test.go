package cmd

import (
	"testing"

	"github.com/sakshamcozykun/kamui/internal/search"
)

func TestFilterReadingResultsDropsMetadataCatalogues(t *testing.T) {
	results := []search.Result{
		{Site: "Library Genesis", Title: "Dune", URL: "https://libgen.li/edition.php?id=1"},
		{Site: "Open Library", Title: "Dune", URL: "https://openlibrary.org/works/OL1W/Dune"},
		{Site: "Amazon", Title: "Dune", URL: "https://www.amazon.co.uk/dp/123"},
		{Site: "PDF Room", Title: "Dune", URL: "https://pdfroom.com/books/dune/abc"},
	}
	got := filterReadingResults(results)
	if len(got) != 2 {
		t.Fatalf("got %d results, want 2: %+v", len(got), got)
	}
	if got[0].Site != "Library Genesis" || got[1].Site != "PDF Room" {
		t.Fatalf("unexpected results: %+v", got)
	}
}
