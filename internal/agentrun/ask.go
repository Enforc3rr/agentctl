package agentrun

import (
	"context"
	"errors"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// Ask sends one prompt to a provider and returns the text of its answer. The
// request has no tools, so the model can only answer in text. It reuses the
// byok clients (retries, redirect and key-redaction rules included). key is
// sent only in the provider's auth header. model "" means the provider's
// default (anthropic only). baseURL "" is the provider's own address; it is
// meant for tests and compatible endpoints.
func Ask(ctx context.Context, providerName, modelName, baseURL, key, system, prompt string) (string, error) {
	if key == "" {
		return "", errors.New("no API key for " + providerName)
	}
	spec := model.ManagedSpec{Provider: providerName, Model: modelName, BaseURL: baseURL}
	p, err := newProvider(spec, key, newHTTPAPI(key))
	if err != nil {
		return "", err
	}
	a, err := p.chat(ctx, system, []msg{{Role: "user", Text: prompt}}, nil, nil)
	if err != nil {
		return "", err
	}
	switch {
	case a.Refused != nil:
		return "", errors.New("the model refused: " + *a.Refused)
	case a.Filtered:
		return "", errors.New("the provider's content filter blocked the answer")
	}
	t := strings.TrimSpace(a.Text)
	if t == "" {
		return "", errors.New("the model sent an empty answer")
	}
	return t, nil
}
