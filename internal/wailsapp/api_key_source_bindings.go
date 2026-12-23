package wailsapp

import (
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/rescale/rescale-int/internal/config"
)

// CredentialSourceDTO describes where the Setup screen's active API key came
// from without exposing the key value.
type CredentialSourceDTO struct {
	Source              string `json:"source"`
	Label               string `json:"label"`
	Detail              string `json:"detail"`
	Warning             string `json:"warning"`
	HasAPIKey           bool   `json:"hasApiKey"`
	HasSavedToken       bool   `json:"hasSavedToken"`
	EnvironmentPresent  bool   `json:"environmentPresent"`
	LegacyConfigPresent bool   `json:"legacyConfigPresent"`
}

// ClearSavedAPIKeyResultDTO reports the result of removing the saved token file.
type ClearSavedAPIKeyResultDTO struct {
	Removed          bool                `json:"removed"`
	Message          string              `json:"message"`
	CredentialSource CredentialSourceDTO `json:"credentialSource"`
}

// ClearSavedAPIKey removes the saved token files and refreshes in-memory config
// from the remaining GUI-supported sources.
func (a *App) ClearSavedAPIKey() (ClearSavedAPIKeyResultDTO, error) {
	removed, err := removeSavedAPIKeyTokenFiles()
	if err != nil {
		return ClearSavedAPIKeyResultDTO{
			Removed:          removed > 0,
			Message:          "Failed to remove saved API key",
			CredentialSource: a.GetCredentialSource(),
		}, fmt.Errorf("failed to remove saved API key: %w", err)
	}

	if a.engine != nil {
		apiKey, _ := resolveGUIAPIKeySource()
		a.changeConfig(func(cfg *config.Config) { cfg.APIKey = apiKey })
	}

	source := a.GetCredentialSource()
	message := "No saved API key file was present"
	if removed > 0 {
		switch source.Source {
		case "environment":
			message = "Saved API key removed. Active key now comes from RESCALE_API_KEY."
		case "":
			message = "Saved API key removed. No API key is configured."
		default:
			message = fmt.Sprintf("Saved API key removed. Active source is now %s.", source.Label)
		}
		if a.engine != nil {
			a.logInfo("config", "Saved API key token file removed")
		} else {
			wailsLogger.Info().Msg("Saved API key token file removed")
		}
	}

	return ClearSavedAPIKeyResultDTO{
		Removed:          removed > 0,
		Message:          message,
		CredentialSource: source,
	}, nil
}

// GetCredentialSource returns the active GUI credential source for Setup.
func (a *App) GetCredentialSource() CredentialSourceDTO {
	activeKey := ""
	if cfg := a.settings(); cfg != nil {
		activeKey = strings.TrimSpace(cfg.APIKey)
	}

	resolvedKey, source := resolveGUIAPIKeySource()
	if activeKey == "" {
		source = ""
	} else if resolvedKey == "" || activeKey != resolvedKey {
		source = "direct-input"
	}

	dto := CredentialSourceDTO{
		Source:              source,
		HasAPIKey:           activeKey != "",
		HasSavedToken:       savedAPIKeyTokenPresent(),
		EnvironmentPresent:  os.Getenv("RESCALE_API_KEY") != "",
		LegacyConfigPresent: legacyAPIKeyPresent(),
	}

	switch source {
	case "token-file":
		dto.Label = "Saved token file"
		dto.Detail = "Stored in Interlink's per-user token file."
	case "environment":
		dto.Label = "RESCALE_API_KEY environment variable"
		dto.Detail = "Read from the current process environment."
		if runtime.GOOS == "windows" {
			dto.Warning = "On Windows, environment variables may be user-scoped or machine-scoped. Interlink reads this value but does not save it at startup."
		}
	case "direct-input":
		dto.Label = "Direct input"
		dto.Detail = "Current value has not been saved to the token file."
	case "":
		dto.Label = "Not configured"
		dto.Detail = "No API key is currently active."
	}

	if dto.LegacyConfigPresent {
		dto.Warning = appendCredentialWarning(dto.Warning, "A legacy apiconfig file still contains an API key; the GUI is not using it as the active source.")
	}

	return dto
}

func appendCredentialWarning(existing, next string) string {
	if existing == "" {
		return next
	}
	return existing + " " + next
}

func resolveGUIAPIKeySource() (string, string) {
	if tokenPath := config.GetDefaultTokenPath(); tokenPath != "" {
		if key, err := config.ReadTokenFile(tokenPath); err == nil && key != "" {
			return key, "token-file"
		}
	}
	if envKey := strings.TrimSpace(os.Getenv("RESCALE_API_KEY")); envKey != "" {
		return envKey, "environment"
	}
	return "", ""
}

func savedAPIKeyTokenPresent() bool {
	_, source := resolveGUIAPIKeySource()
	return source == "token-file"
}

func legacyAPIKeyPresent() bool {
	home := getHomeDir()
	if home == "" {
		return false
	}
	cfg, err := config.LoadAPIConfig(config.APIConfigPathForUser(home))
	return err == nil && strings.TrimSpace(cfg.APIKey) != ""
}

// removeSavedAPIKeyTokenFiles removes every token file the app reads and says
// how many there were. GetDefaultTokenPath names this version's file while it is
// there, and then an earlier version's.
func removeSavedAPIKeyTokenFiles() (removed int, err error) {
	for {
		tokenPath := config.GetDefaultTokenPath()
		if tokenPath == "" {
			return removed, nil
		}
		if err := os.Remove(tokenPath); os.IsNotExist(err) {
			return removed, nil
		} else if err != nil {
			return removed, err
		}
		removed++
	}
}
