package taskmcp

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// workerOffers are the available offers that this process published, by their
// private keys. An offer lasts six minutes, but its agent can wait longer.
type workerOffers struct {
	mu   sync.Mutex // Also keeps a renewal from overtaking a withdrawal.
	kept map[string]handoff.Advertise
}

func (c *connection) advertise(ctx context.Context, _ *mcp.CallToolRequest, in handoff.Advertise) (*mcp.CallToolResult, handoff.Worker, error) {
	in.WorkerKey = normalizedKey(in.WorkerKey)
	in.Profile = c.publicProfile(in.Profile)
	c.offers.mu.Lock()
	defer c.offers.mu.Unlock()
	worker, err := c.sendOffer(ctx, in)
	if !in.Available {
		delete(c.offers.kept, in.WorkerKey)
	} else if err == nil {
		if c.offers.kept == nil {
			c.offers.kept = map[string]handoff.Advertise{}
		}
		c.offers.kept[in.WorkerKey] = in
	}
	return nil, worker, err
}

func (c *connection) sendOffer(ctx context.Context, in handoff.Advertise) (handoff.Worker, error) {
	var worker handoff.Worker
	err := c.request(ctx, http.MethodPost, "/handoffs/"+handoff.AdvertiseWorkerTool, "", "", in, &worker)
	return worker, err
}

// serve runs the server until its client leaves. It renews the client's offers
// meanwhile and withdraws them at the end.
func (c *connection) serve(ctx context.Context, server *mcp.Server, transport mcp.Transport) error {
	connected, leave := context.WithCancel(ctx)
	var renewing sync.WaitGroup
	renewing.Go(func() {
		tick := time.NewTicker(2 * time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-connected.Done():
				return
			case <-tick.C:
				c.repeatOffers(connected, true)
			}
		}
	})
	err := server.Run(ctx, transport)
	leave()
	renewing.Wait()
	c.repeatOffers(context.WithoutCancel(ctx), false)
	return err
}

func (c *connection) repeatOffers(ctx context.Context, available bool) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c.offers.mu.Lock()
	defer c.offers.mu.Unlock()
	for _, offer := range c.offers.kept {
		offer.Available = available
		_, _ = c.sendOffer(ctx, offer) // The next renewal tries again.
	}
}
