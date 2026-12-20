package index

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Z1r13/AgentCtx/internal/store"
)

func TestExtractTSSymbols(t *testing.T) {
	src := `export interface Product { sku: string }
export class Importer {
  constructor(private repo: Repo) {}
  async preview(rows: Row[]): Promise<Preview> {
    return this.validate(rows);
  }
  private validate(rows: Row[]) {
    return rows;
  }
}
export function validateRow(headers, row, options = {}) {
  return row;
}
export const parseCsv = (text) => {
  return text;
};
export async function applyImport(csv, repo, options = {}) {
  if (options.confirmed) {
    await repo.save();
  }
}
`
	syms := ExtractSymbols("src/a.ts", src, "typescript")
	want := map[string]struct {
		kind string
		line int
		end  int
	}{
		"Product":     {"interface", 1, 1},
		"Importer":    {"class", 2, 10},
		"preview":     {"method", 4, 6},
		"validate":    {"method", 7, 9},
		"validateRow": {"function", 11, 13},
		"parseCsv":    {"function", 14, 16},
		"applyImport": {"function", 17, 21},
	}
	found := map[string]Symbol{}
	for _, s := range syms {
		found[s.Name] = s
	}
	for name, w := range want {
		s, ok := found[name]
		if !ok {
			t.Fatalf("missing symbol %s in %+v", name, syms)
		}
		if s.Kind != w.kind || s.Line != w.line || s.EndLine != w.end {
			t.Errorf("%s: got kind=%s line=%d end=%d want %+v", name, s.Kind, s.Line, s.EndLine, w)
		}
	}
	if found["preview"].Container != "Importer" {
		t.Errorf("preview container=%q", found["preview"].Container)
	}
}

func TestExtractCSharpPartialOverloadsSameName(t *testing.T) {
	a := `namespace Shop.Inventory {
  public partial class InventoryService {
    public void AddItem(string sku) { AddItem(sku, 1); }
    public void AddItem(string sku, int quantity) { }
    public int Count => 1;
  }
}`
	b := `namespace Shop.Inventory {
  public partial class InventoryService {
    public Item ValidateRow(string line)
    {
      return null;
    }
  }
}`
	itemA := `namespace Shop.Inventory {
  public class Item {
    public string Sku { get; set; }
  }
}`
	itemB := `namespace Shop.Catalog {
  public class Item {
    public string Title { get; set; }
  }
}`
	symsA := ExtractSymbols("A.cs", a, "csharp")
	symsB := ExtractSymbols("B.cs", b, "csharp")
	all := append(append(symsA, symsB...), ExtractSymbols("ItemA.cs", itemA, "csharp")...)
	all = append(all, ExtractSymbols("ItemB.cs", itemB, "csharp")...)
	classes := 0
	items := 0
	adds := 0
	validate := 0
	for _, s := range all {
		switch s.Name {
		case "InventoryService":
			classes++
		case "Item":
			items++
		case "AddItem":
			adds++
		case "ValidateRow":
			validate++
		}
	}
	if classes != 2 {
		t.Errorf("partial class declarations=%d, want 2", classes)
	}
	if items != 2 {
		t.Errorf("same-name classes=%d, want 2", items)
	}
	if adds != 2 {
		t.Errorf("overloads=%d, want 2", adds)
	}
	if validate != 1 {
		t.Errorf("ValidateRow=%d, want 1", validate)
	}
	// ValidateRow must span its block, not just the first line.
	for _, s := range all {
		if s.Name == "ValidateRow" && s.EndLine <= s.Line {
			t.Errorf("ValidateRow range not computed: %+v", s)
		}
	}
}

func TestIndexIncrementalUpdateDeleteAndSearch(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "src"), 0o755)
	os.WriteFile(filepath.Join(dir, "src", "a.ts"), []byte("export function alpha() { return 1 }\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "src", "b.ts"), []byte("export function beta() { return 2 }\n"), 0o644)
	w, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ix, err := Open(w)
	if err != nil {
		t.Fatal(err)
	}
	defer ix.Close()
	st, err := ix.Update()
	if err != nil {
		t.Fatal(err)
	}
	if st.Files != 2 || st.Symbols != 2 {
		t.Fatalf("initial stats: %+v", st)
	}
	// No-op update should not rewrite.
	st2, _ := ix.Update()
	if st2.Updated != 0 || st2.Removed != 0 {
		t.Fatalf("expected no-op update, got %+v", st2)
	}
	// Rename + edit.
	os.Remove(filepath.Join(dir, "src", "b.ts"))
	os.WriteFile(filepath.Join(dir, "src", "a.ts"), []byte("export function alpha() { return 3 }\nexport function gamma() { return 4 }\n"), 0o644)
	st3, err := ix.Update()
	if err != nil {
		t.Fatal(err)
	}
	if st3.Removed != 1 || st3.Updated != 1 {
		t.Fatalf("incremental stats: %+v", st3)
	}
	syms, _ := ix.FindSymbols("beta")
	if len(syms) != 0 {
		t.Fatalf("deleted symbol still present: %+v", syms)
	}
	syms, _ = ix.FindSymbols("gamma")
	if len(syms) != 1 {
		t.Fatalf("new symbol missing: %+v", syms)
	}
	hits, _ := ix.Search("gamma", 10)
	if len(hits) != 1 || hits[0].Path != "src/a.ts" {
		t.Fatalf("search hits: %+v", hits)
	}
	// Unicode text search fallback.
	os.WriteFile(filepath.Join(dir, "src", "note.md"), []byte("Проверка импорта\n"), 0o644)
	ix.Update()
	hits, _ = ix.Search("импорта", 10)
	if len(hits) != 1 || !strings.Contains(hits[0].Text, "импорта") {
		t.Fatalf("unicode search failed: %+v", hits)
	}
}

func TestIndexRebuildAfterDelete(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.ts"), []byte("export function keep() {}\n"), 0o644)
	w, _ := store.Open(dir)
	ix, err := Open(w)
	if err != nil {
		t.Fatal(err)
	}
	ix.Update()
	ix.Close()
	os.Remove(filepath.Join(dir, ".ai", "local", "index.db"))
	ix2, err := Open(w)
	if err != nil {
		t.Fatal(err)
	}
	defer ix2.Close()
	st, err := ix2.Update()
	if err != nil || st.Files != 1 {
		t.Fatalf("rebuild failed: %+v err=%v", st, err)
	}
}
