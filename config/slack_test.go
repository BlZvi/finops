package config

import "testing"

func TestSlackBotNeedsTokenAndChannelID(t *testing.T) {
	for _, c := range []struct {
		bot SlackBotConfig
		ok  bool
	}{
		{SlackBotConfig{}, true},
		{SlackBotConfig{BotToken: "env:T", Channel: "C0123456789"}, true},
		{SlackBotConfig{BotToken: "env:T", Channel: "#finops"}, false},
		{SlackBotConfig{AppToken: "env:T", Channel: "C0123456789"}, false},
	} {
		cfg := Config{SlackBot: c.bot}
		cfg.ApplyDefaults()
		if err := cfg.Validate(); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c.bot, err)
		}
	}
}
