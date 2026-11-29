package privacy

import "github.com/AndrewK4758/aklapper/packages/go/kit/internalauth"

// LoadAbortConfigFromEnv loads merged AI_PRIVACY_DENYLIST (or AI_PRIVACY_DENYLIST_FILE)
// and DOSSIER_PRIVACY_DENYLIST in fail-closed abort mode so neither denylist matches
// nor built-in secret matches emit literal "[REDACTED]" placeholders.
func LoadAbortConfigFromEnv() (*Config, error) {
	raw, err := resolveEnvDenylistRaw()
	if err != nil {
		return nil, err
	}

	cfg, err := LoadConfig(ConfigInput{
		RawDenylist:    raw,
		DenylistAction: ActionAbort,
		SecretAction:   ActionAbort,
	})
	if err != nil {
		return nil, err
	}

	if cfg.DenylistTermCount == 0 && internalauth.IsProductionEnv() {
		logPrivacySeam("UNSOUND_CONDITION", "privacy.abort_guard.denylist_empty", map[string]any{
			"builtInSecretActive": true,
		})
	}
	return cfg, nil
}
