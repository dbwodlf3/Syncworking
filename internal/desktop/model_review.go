package desktop

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

// ModelReviewSetting tells whether the signed-in clients of this PC may answer
// task questions and check completed work in the background. That sends task
// reports and selected shared text to their provider.
type ModelReviewSetting struct {
	Allowed bool
	Fixed   bool `json:",omitempty"` // The environment of the app allows it.
}

func (d *Desktop) modelReviewPath() string {
	return filepath.Join(filepath.Dir(d.lastProjectPath), "model-review.json")
}

func (d *Desktop) ModelReview() (ModelReviewSetting, error) {
	if os.Getenv("SYNCWORKING_ALLOW_MODEL_REVIEW") == "1" {
		return ModelReviewSetting{Allowed: true, Fixed: true}, nil
	}
	var setting ModelReviewSetting
	if d.lastProjectPath == "" { // A headless agent has only its environment.
		return setting, nil
	}
	_, err := manifest.Read(d.modelReviewPath(), &setting)
	return setting, err
}

func (d *Desktop) SetModelReview(allowed bool) error {
	if d.lastProjectPath == "" {
		return errors.New("이 설정은 데스크톱 앱에서 바꿀 수 있습니다")
	}
	return atomicfile.WriteJSON(d.modelReviewPath(), ModelReviewSetting{Allowed: allowed})
}

func (d *Desktop) modelReviewAllowed() bool {
	setting, err := d.ModelReview()
	return err == nil && setting.Allowed
}
