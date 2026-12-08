package bootstrap

import (
	"github.com/nigelteosw/eggy/internal/config"
	"github.com/nigelteosw/eggy/internal/panel"
)

// accountDirectory answers "who are the accounts" from config.yaml as it is
// now, so an account added or removed in the panel counts before a restart.
// With no path (safe mode, tests) it answers from the config it was given.
// A file that does not load or validate has no accounts: nobody is let in on
// the strength of a document Eggy would refuse to start from.
type accountDirectory struct {
	configPath string
	initial    config.Config
}

func newAccountDirectory(configPath string, initial config.Config) panel.AccountDirectory {
	return accountDirectory{configPath: configPath, initial: initial}
}

func (d accountDirectory) current() (config.Config, bool) {
	if d.configPath == "" {
		if err := d.initial.Validate(); err != nil {
			return config.Config{}, false
		}
		return d.initial, true
	}
	cfg, err := config.LoadDocument(d.configPath)
	if err != nil || cfg.Validate() != nil {
		return config.Config{}, false
	}
	return cfg, true
}

func accountRecord(account config.AccountConfig) panel.AccountRecord {
	return panel.AccountRecord{ID: account.ID, Name: account.Name, TelegramUserID: account.TelegramUserID, DiscordUserID: account.DiscordUserID, Admin: account.Role == config.RoleAdmin, Username: account.Username, Email: account.Email}
}

func (d accountDirectory) Account(id string) (panel.AccountRecord, bool) {
	cfg, valid := d.current()
	if !valid {
		return panel.AccountRecord{}, false
	}
	account, ok := cfg.Account(id)
	if !ok {
		return panel.AccountRecord{}, false
	}
	return accountRecord(account), true
}

// PasswordAccountID is the environment login's binding as the config is
// now. Compared against the boot-time binding on every environment login,
// so a rebinding after boot refuses rather than hands the operator's
// password to someone else.
func (d accountDirectory) PasswordAccountID() string {
	cfg, valid := d.current()
	if !valid {
		return ""
	}
	return cfg.PasswordAccountID()
}

func (d accountDirectory) TelegramEnabled() bool {
	cfg, valid := d.current()
	return valid && cfg.TelegramEnabled()
}

func (d accountDirectory) Accounts() []panel.AccountRecord {
	cfg, valid := d.current()
	if !valid {
		return nil
	}
	accounts := cfg.Principals()
	records := make([]panel.AccountRecord, 0, len(accounts))
	for _, account := range accounts {
		records = append(records, accountRecord(account))
	}
	return records
}

// ModelPin is the model an admin pinned for the account, as the config is now.
func (d accountDirectory) ModelPin(id string) (string, bool) {
	cfg, valid := d.current()
	if !valid {
		return "", false
	}
	account, ok := cfg.Account(id)
	if !ok || account.Model == "" {
		return "", false
	}
	return account.Model, true
}

// AdminNames is who a person with a pinned model is pointed at.
func (d accountDirectory) AdminNames() []string {
	cfg, valid := d.current()
	if !valid {
		return nil
	}
	return cfg.AdminNames()
}
