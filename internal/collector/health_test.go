package collector

import (
	"testing"
	"time"
)

func TestDefaultStaleAfter(t *testing.T) {
	d, err := DefaultStaleAfter("0 */6 * * *")
	if err != nil || d != 12*time.Hour+15*time.Minute {
		t.Fatalf("6h schedule -> %v %v", d, err)
	}
	d, _ = DefaultStaleAfter("*/30 * * * *")
	if d != time.Hour+15*time.Minute {
		t.Fatalf("30m schedule -> %v", d)
	}
	if _, err := DefaultStaleAfter("not a cron"); err == nil {
		t.Fatal("bad schedule accepted")
	}
}
