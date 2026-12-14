package maintenance

import (
	"testing"
	"time"
)

func TestAssessmentCountComesFromModule(t *testing.T) {
	svc, _, _ := open(t)
	svc.Nightly = func(int, time.Time) (map[string]int64, error) {
		return map[string]int64{"assessments": 2}, nil
	}
	res, err := svc.Run()
	if err != nil || res.Error != "" || res.Deleted["assessments"] != 2 {
		t.Fatalf("run = %+v, %v", res, err)
	}
}
