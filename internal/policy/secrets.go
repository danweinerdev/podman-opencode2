package policy

import (
	"errors"
	"strings"
)

// ProviderSecretSpec maps a Podman secret name (and an optional alias) to the
// provider environment variable OpenCode2 reads.
type ProviderSecretSpec struct {
	EnvVar  string
	Primary string
	Alias   string // "" when there is none
}

// ProviderSecretSpecs are the known provider secrets. openapi-api-key is a
// compatibility alias for openai-api-key.
var ProviderSecretSpecs = []ProviderSecretSpec{
	{"OPENAI_API_KEY", "openai-api-key", "openapi-api-key"},
	{"ANTHROPIC_API_KEY", "anthropic-api-key", ""},
	{"DEEPSEEK_API_KEY", "deepseek-api-key", ""},
	{"GROQ_API_KEY", "groq-api-key", ""},
	{"GOOGLE_API_KEY", "google-api-key", ""},
	{"GEMINI_API_KEY", "gemini-api-key", ""},
	{"GOOGLE_GENERATIVE_AI_API_KEY", "google-generative-ai-api-key", ""},
	{"MISTRAL_API_KEY", "mistral-api-key", ""},
	{"XAI_API_KEY", "xai-api-key", ""},
	{"OPENROUTER_API_KEY", "openrouter-api-key", ""},
	{"PERPLEXITY_API_KEY", "perplexity-api-key", ""},
	{"COHERE_API_KEY", "cohere-api-key", ""},
	{"TOGETHER_API_KEY", "together-api-key", ""},
	{"AZURE_OPENAI_API_KEY", "azure-openai-api-key", ""},
}

// PrimarySecretNames returns the canonical secret names in table order.
func PrimarySecretNames() []string {
	names := make([]string, len(ProviderSecretSpecs))
	for i, spec := range ProviderSecretSpecs {
		names[i] = spec.Primary
	}
	return names
}

// CanonicalSecretName resolves a requested secret name, or its alias, to the
// canonical provider secret name.
func CanonicalSecretName(name string) (string, error) {
	for _, spec := range ProviderSecretSpecs {
		if name == spec.Primary || (spec.Alias != "" && name == spec.Alias) {
			return spec.Primary, nil
		}
	}
	return "", errors.New("unknown provider secret name: " + name +
		" (valid names: " + strings.Join(PrimarySecretNames(), ", ") + ")")
}

// SecretEnvTarget returns the provider variable a configured provider_secrets
// entry (a primary name or alias) injects.
func SecretEnvTarget(name string) (string, bool) {
	for _, spec := range ProviderSecretSpecs {
		if name == spec.Primary || (spec.Alias != "" && name == spec.Alias) {
			return spec.EnvVar, true
		}
	}
	return "", false
}
