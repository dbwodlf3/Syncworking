package taskmcp

import (
	"context"
	"errors"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
)

// ShowWindow asks the desktop app that owns this state directory to bring its
// window forward and to set up the tools selected in the installer.
func ShowWindow(ctx context.Context, state string, setup []string) error {
	return launchAgain(ctx, state, agentapi.ShowWindow{Setup: setup})
}

// ResumeAtLogin asks that app to go on with the projects that ran before Windows
// restarted.
func ResumeAtLogin(ctx context.Context, state string) error {
	return launchAgain(ctx, state, agentapi.ShowWindow{Login: true})
}

func launchAgain(ctx context.Context, state string, launch agentapi.ShowWindow) error {
	api, err := newLocalAPI(state, "", agentapi.ManagementTokenFile)
	if err != nil {
		return err
	}
	defer api.close()
	err = api.do(ctx, "POST", "/window/show", nil, nil, launch, new(struct{}))
	if errors.Is(err, errUnknownRequest) {
		return agentapi.ErrEarlierVersion
	}
	return err
}
