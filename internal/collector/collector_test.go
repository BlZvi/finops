package collector

import (
	"testing"
	"time"
)

func TestDetectAnomalies(t *testing.T) {
	today := time.Date(2025, 3, 20, 0, 0, 0, 0, time.UTC)
	spike := map[string]float64{}
	flat := map[string]float64{}
	for i := 1; i <= 15; i++ {
		d := today.AddDate(0, 0, -i).Format("2006-01-02")
		spike[d], flat[d] = 100+float64(i%2), 100+float64(i%2)
	}
	spike[today.AddDate(0, 0, -1).Format("2006-01-02")] = 900
	got := DetectAnomalies("gcp", "p", map[string]map[string]float64{"Compute": spike, "SQL": flat}, today, 100)
	if len(got) != 1 || got[0].Service != "Compute" || got[0].Source != "finops" {
		t.Fatalf("%+v", got)
	}
	if len(DetectAnomalies("gcp", "p", map[string]map[string]float64{"Compute": spike}, today, 5000)) != 0 {
		t.Fatal("min impact ignored")
	}
}
