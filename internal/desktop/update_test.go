package desktop

import "testing"

func TestUpdateDownloadRequiresMatchingCheck(t *testing.T) {
	desktop := &Desktop{}
	if err := desktop.OpenUpdateDownload("v1.10.0"); err == nil {
		t.Fatal("accepted a version before checking")
	}
	desktop.updateTag = "v1.10.0"
	if err := desktop.OpenUpdateDownload("v1.11.0"); err == nil {
		t.Fatal("accepted a version different from the checked release")
	}
}
