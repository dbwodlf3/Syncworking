//go:build !windows

package desktop

import "net/http"

func (d *Desktop) registerSecretInbox(*http.ServeMux)                     {}
func (d *Desktop) agentSendSecret(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }
