package policy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// LocalProvidersNPM is the only provider package a local catalog may name.
const LocalProvidersNPM = "@ai-sdk/openai-compatible"

// LocalCatalog is the local provider catalog's schema, the fields
// docs/LOCAL_PROVIDERS.md describes. Unknown keys are refused by
// UnmarshalJSON; the values that are not part of the shape are ignored by
// this type but still scanned for credential field names.
type LocalCatalog struct {
	Schema   string                    `json:"$schema"`
	Provider map[string]*LocalProvider `json:"provider"`
}

// LocalProvider is one provider entry.
type LocalProvider struct {
	NPM     string                 `json:"npm"`
	Name    *string                `json:"name"`
	Options LocalProviderOptions   `json:"options"`
	Models  map[string]*LocalModel `json:"models"`
}

// LocalProviderOptions are the provider's OpenCode-compatible settings; only
// baseURL is required.
type LocalProviderOptions struct {
	BaseURL string `json:"baseURL"`
}

// LocalModel is one model entry.
type LocalModel struct {
	Name  *string          `json:"name"`
	Limit *LocalModelLimit `json:"limit"`
}

// LocalModelLimit holds the optional token limits. Zero and negative values
// are refused; null takes the default of no limit.
type LocalModelLimit struct {
	Context *json.Number `json:"context"`
	Output  *json.Number `json:"output"`
}

// UnmarshalJSON decodes the catalog's top-level object and refuses any key
// but the two the schema allows.
func (c *LocalCatalog) UnmarshalJSON(data []byte) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return err
	}
	keys := make([]string, 0, len(top))
	for key := range top {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if key != "$schema" && key != "provider" {
			return fmt.Errorf("unknown key %q", key)
		}
	}
	type catalog LocalCatalog
	if err := json.Unmarshal(data, (*catalog)(c)); err != nil {
		return err
	}
	return nil
}

// LocalCatalogValid reports whether the decoded catalog satisfies the
// constrained provider-only shape.
func LocalCatalogValid(c LocalCatalog) bool {
	if len(c.Provider) == 0 {
		return false
	}
	for name, provider := range c.Provider {
		if name == "" || provider == nil {
			return false
		}
		if provider.NPM != LocalProvidersNPM {
			return false
		}
		if provider.Name != nil && *provider.Name == "" {
			return false
		}
		if provider.Options.BaseURL == "" {
			return false
		}
		if len(provider.Models) == 0 {
			return false
		}
		for modelName, model := range provider.Models {
			if modelName == "" || model == nil {
				return false
			}
			if model.Name != nil && *model.Name == "" {
				return false
			}
			if model.Limit == nil {
				continue
			}
			for _, limit := range []*json.Number{model.Limit.Context, model.Limit.Output} {
				if limit == nil {
					continue
				}
				value, err := limit.Float64()
				if err != nil || !(value > 0) {
					return false
				}
			}
		}
	}
	return true
}

// credentialKeys are the expansions of the credential key pattern
// ^(api[-_]?key|authorization|headers|token|access[-_]?token|secret
// |client[-_]?secret|password|credential|credentials)$, case-folded.
var credentialKeys = map[string]bool{
	"apikey": true, "api-key": true, "api_key": true,
	"authorization": true,
	"headers":       true,
	"token":         true,
	"accesstoken":   true, "access-token": true, "access_token": true,
	"secret":       true,
	"clientsecret": true, "client-secret": true, "client_secret": true,
	"password":    true,
	"credential":  true,
	"credentials": true,
}

// IsCredentialKey reports whether an object key is an obvious credential field
// name, case-insensitively.
func IsCredentialKey(key string) bool {
	for known := range credentialKeys {
		if strings.EqualFold(key, known) {
			return true
		}
	}
	return false
}

// HasCredentialKey reports whether any object key at any depth of raw is an
// obvious credential field name. The catalog may not carry credentials, in
// known or unknown fields, and the check walks objects and arrays alike.
func HasCredentialKey(raw []byte) bool {
	return walkCredentialValue(raw)
}

// walkCredentialValue reports whether one value carries a credential key.
func walkCredentialValue(value []byte) bool {
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	tok, err := dec.Token()
	if err != nil {
		return false
	}
	switch tok {
	case json.Delim('{'):
		for dec.More() {
			keyToken, err := dec.Token()
			if err != nil {
				return false
			}
			key, _ := keyToken.(string)
			if IsCredentialKey(key) {
				return true
			}
			var nested json.RawMessage
			if err := dec.Decode(&nested); err != nil {
				return false
			}
			if walkCredentialValue(nested) {
				return true
			}
		}
	case json.Delim('['):
		for dec.More() {
			var nested json.RawMessage
			if err := dec.Decode(&nested); err != nil {
				return false
			}
			if walkCredentialValue(nested) {
				return true
			}
		}
	}
	return false
}
