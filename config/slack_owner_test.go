package config

import "testing"

func TestSlackOwnerAndQuestionGates(t *testing.T) {
	valid := Config{AI: AIConfig{Provider: "openai", Model: "example"}, SlackBot: SlackBotConfig{
		Channel: "C1234567", TeamID: "T1234567", AppToken: "env:APP", BotToken: "env:BOT",
		Owners: map[string]string{"ann": "U1234567"}, OwnerReminders: true,
		AIQuestions: true, AllowAIDataSharing: true, AIUsers: []string{"U1234567"},
	}}
	valid.ApplyDefaults()
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for i, change := range []func(*SlackBotConfig){
		func(b *SlackBotConfig) { b.TeamID = "" },
		func(b *SlackBotConfig) { b.AppToken = "" },
		func(b *SlackBotConfig) { b.Owners = nil },
		func(b *SlackBotConfig) { b.Owners = map[string]string{"ann": "C1234567"} },
		func(b *SlackBotConfig) { b.AIUsers = nil },
		func(b *SlackBotConfig) { b.AIUsers = []string{"@everyone"} },
		func(b *SlackBotConfig) { b.AllowAIDataSharing = false },
		func(b *SlackBotConfig) { b.ReminderLead = "0h" },
	} {
		bad := valid
		change(&bad.SlackBot)
		if err := bad.Validate(); err == nil {
			t.Errorf("accepted unsafe config %d", i)
		}
	}
}
