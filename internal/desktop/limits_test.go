package desktop

import (
	"context"
	"net/http"
	"time"
)

// The app gives up early, because a person waits for it. A PC that runs tests
// can be busy for seconds at any moment, so the tests have more time. A change
// still waits longer than a read.
func init() { pollLimit, folderLookWait, peerLimit = applyLimit-time.Second, time.Minute, time.Minute }

// impatientClient does not wait for an engine that is too busy to answer in time.
type impatientClient struct {
	http.RoundTripper
	busy func(r *http.Request) bool
}

func (client impatientClient) RoundTrip(r *http.Request) (*http.Response, error) {
	if client.busy(r) {
		return nil, context.DeadlineExceeded
	}
	return client.RoundTripper.RoundTrip(r)
}
