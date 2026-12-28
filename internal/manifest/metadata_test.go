package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadIntactTreatsUnusableRecordsAsMissing(t *testing.T) {
	directory := t.TempDir()
	type record struct{ Name string }
	for name, contents := range map[string]string{
		"empty": "", "null value": " \nnull\t", "cut off": `{"Name":"a`, "other type": `{"Name":["a"]}`, "zeros": strings.Repeat("\x00", 512),
		"oversized": `{"Name":"` + strings.Repeat("a", MaxRecordBytes) + `"}`,
	} {
		path := filepath.Join(directory, name)
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		if value, found, err := ReadIntact[record](path); found || err != nil || value != (record{}) {
			t.Errorf("%s record: %+v, %v, %v", name, value, found, err)
		}
	}
	for _, path := range []string{directory, filepath.Join(directory, "missing")} {
		if _, found, err := ReadIntact[record](path); found || err != nil {
			t.Errorf("no record at %s: %v, %v", path, found, err)
		}
	}
	path := filepath.Join(directory, "intact")
	if err := Write(path, record{"notes"}); err != nil {
		t.Fatal(err)
	}
	if value, found, err := ReadIntact[record](path); !found || err != nil || value.Name != "notes" {
		t.Errorf("intact record: %+v, %v, %v", value, found, err)
	}
}
