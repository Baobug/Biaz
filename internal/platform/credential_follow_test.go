package platform

import (
	"database/sql"
	"testing"
)

func TestSavedKeyChangeIsUsedOnNextRun(t *testing.T) {
	s := testStore(t)
	item := RuntimeItem{ID: "main", Name: "Main", Enabled: true, BaseURL: "https://api.example.com", APIFormat: "chat_completions", Model: "model"}
	first, err := s.SaveRuntime("providers", RuntimeInput{RuntimeItem: item, Token: "old-key"})
	if err != nil {
		t.Fatal(err)
	}
	frozen := first
	if !frozen.CredentialConfigured || frozen.CredentialRef == "" {
		t.Fatal("credential missing after first save")
	}
	if _, err = s.SaveRuntime("providers", RuntimeInput{RuntimeItem: item, Token: "new-key"}); err != nil {
		t.Fatal(err)
	}
	resolve := func(frozen RuntimeItem) (string, error) {
		var token string
		err := s.transaction(func(tx *sql.Tx) error {
			var e error
			token, e = s.currentProviderToken(tx, frozen)
			return e
		})
		return token, err
	}
	if got, err := resolve(frozen); err != nil || got != "new-key" {
		t.Fatal("rotation did not return the current credential", err)
	}
	for _, change := range []func(*RuntimeItem){func(v *RuntimeItem) { v.BaseURL += "/other" }, func(v *RuntimeItem) { v.ID = "missing" }, func(v *RuntimeItem) { v.ID = "" }, func(v *RuntimeItem) { v.APIFormat = "responses" }, func(v *RuntimeItem) { v.AuthMode = "x-api-key" }} {
		changed := frozen
		change(&changed)
		if got, err := resolve(changed); err == nil || got != "" {
			t.Fatal("unexpected credential for incompatible provider")
		}
	}
	disabled := item
	disabled.Enabled = false
	if _, err = s.SaveRuntime("providers", RuntimeInput{RuntimeItem: disabled}); err != nil {
		t.Fatal(err)
	}
	if got, err := resolve(frozen); err == nil || got != "" {
		t.Fatal("disabled provider returned a credential")
	}
	if _, err = s.SaveRuntime("providers", RuntimeInput{RuntimeItem: item, ClearToken: true}); err != nil {
		t.Fatal(err)
	}
	if got, err := resolve(frozen); err == nil || got != "" {
		t.Fatal("cleared provider returned a credential")
	}
}
