package config

import "testing"

func TestExampleConfigLoads(t *testing.T) {
	c, err := LoadConfig("../config.example.toml")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Connections) < 15 || c.SyncSchedule != "0 */6 * * *" || c.AI.Provider != "openai" || len(c.Notify) != 1 {
		t.Fatalf("%d conns, %q, %+v", len(c.Connections), c.SyncSchedule, c.AI)
	}
	for _, f := range c.Connections {
		if f.Name == "aws-org" && f.Params["base_method"] != "profile" {
			t.Fatal("params not parsed")
		}
	}
}
