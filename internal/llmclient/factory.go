package llmclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tyemirov/llm-proxy/pkg/llmproxyclient"
	"github.com/tyemirov/utils/llm"
)

const (
	FallbackProvider          = "openai"
	defaultRequestTimeout     = 60 * time.Second
	transportRequiredMessage  = "llm internal transport is required"
	providerRequiredMessage   = "llm llm_proxy provider is required"
	baseURLRequiredMessage    = "llm base_url is required"
	credentialRequiredMessage = "llm credential is required"
	modelRequiredMessage      = "llm model is required"
	priorityRequiredMessage   = "llm connection priority must be positive"
	priorityUniqueMessage     = "llm connection priorities must be unique"
	connectionRequiredMessage = "llm requires at least one connection credential"
	connectionLLMProxy        = "llm_proxy"
	completionTokensMessage   = "llm max_completion_tokens must be non-negative"
)

// Transport identifies how chat requests are sent.
type Transport string

const (
	// TransportOpenAICompatible sends requests to an OpenAI-compatible chat completions endpoint.
	TransportOpenAICompatible Transport = "openai_compatible"
	// TransportLLMProxy sends requests to the MPR LLM Proxy v2 endpoint.
	TransportLLMProxy Transport = "llm_proxy"
)

// OpenAIConnectionProfile stores the direct OpenAI connection defined in config.yml.
type OpenAIConnectionProfile struct {
	Priority            int    `yaml:"priority"`
	BaseURL             string `yaml:"base_url"`
	Credential          string `yaml:"credential"`
	Model               string `yaml:"model"`
	Effort              string `yaml:"effort"`
	MaxCompletionTokens int    `yaml:"max_completion_tokens"`
}

// LLMProxyConnectionProfile stores the llm-proxy connection and its upstream selection.
type LLMProxyConnectionProfile struct {
	Priority            int    `yaml:"priority"`
	BaseURL             string `yaml:"base_url"`
	Credential          string `yaml:"credential"`
	Provider            string `yaml:"provider"`
	Model               string `yaml:"model"`
	Effort              string `yaml:"effort"`
	MaxCompletionTokens int    `yaml:"max_completion_tokens"`
}

// ConnectionProfiles stores the ordered LLM connection candidates.
type ConnectionProfiles struct {
	OpenAI   OpenAIConnectionProfile   `yaml:"openai"`
	LLMProxy LLMProxyConnectionProfile `yaml:"llm_proxy"`
}

// LLMProxySelection overrides the configured llm-proxy upstream for one operation.
type LLMProxySelection struct {
	Provider string `mapstructure:"provider"`
	Model    string `mapstructure:"model"`
}

// RuntimeConfig stores request behavior shared by every connection candidate.
type RuntimeConfig struct {
	Session             *ConnectionSession
	Effort              string
	MaxCompletionTokens int
	HTTPClient          llm.HTTPClient
	RequestTimeout      time.Duration
	RetryAttempts       int
	RetryInitialBackoff time.Duration
	RetryMaxBackoff     time.Duration
	RetryBackoffFactor  float64
}

// Config describes the configured chat client.
type Config struct {
	Transport           Transport
	Provider            string
	BaseURL             string
	APIKey              string
	Model               string
	Effort              string
	MaxCompletionTokens int
	HTTPClient          llm.HTTPClient
	RequestTimeout      time.Duration
	RetryAttempts       int
	RetryInitialBackoff time.Duration
	RetryMaxBackoff     time.Duration
	RetryBackoffFactor  float64
}

// ClientFactory constructs one internal connection client.
type ClientFactory func(Config) (llm.ChatClient, error)

type proxyChatClient struct {
	client                llmproxyclient.Client
	model                 string
	effort                string
	maxCompletionTokens   int
	requestTimeoutSeconds int
}

type prioritizedClientCandidate struct {
	name   string
	client llm.ChatClient
}

type prioritizedChatClient struct {
	session    *ConnectionSession
	candidates []prioritizedClientCandidate
}

type prioritizedConfigCandidate struct {
	name     string
	priority int
	config   Config
}

type openAIChatClient struct {
	client llm.ChatClient
}

func parseInternalTransport(rawValue string) (Transport, error) {
	trimmedValue := strings.TrimSpace(rawValue)
	if trimmedValue == "" {
		return "", errors.New(transportRequiredMessage)
	}
	transport := Transport(trimmedValue)
	switch transport {
	case TransportOpenAICompatible, TransportLLMProxy:
		return transport, nil
	default:
		return "", fmt.Errorf("unsupported llm transport %q", trimmedValue)
	}
}

// NormalizeProvider validates and normalizes one public provider selector.
func NormalizeProvider(rawProvider string) (string, error) {
	normalizedProvider := strings.ToLower(strings.TrimSpace(rawProvider))
	if normalizedProvider == "" {
		return "", errors.New(providerRequiredMessage)
	}
	return normalizedProvider, nil
}

// Validate checks the complete connection schema before command execution.
func (profiles ConnectionProfiles) Validate() error {
	_, configurationError := profiles.orderedConfigurations(LLMProxySelection{}, RuntimeConfig{})
	return configurationError
}

// NewPrioritizedFactory builds one client that attempts configured connections in priority order.
func NewPrioritizedFactory(
	profiles ConnectionProfiles,
	selection LLMProxySelection,
	runtimeConfiguration RuntimeConfig,
	clientFactory ClientFactory,
) (llm.ChatClient, error) {
	candidates, configurationError := profiles.orderedConfigurations(selection, runtimeConfiguration)
	if configurationError != nil {
		return nil, configurationError
	}
	if runtimeConfiguration.Session == nil {
		return nil, errors.New(connectionSessionRequiredMessage)
	}
	if clientFactory == nil {
		clientFactory = NewFactory
	}

	clients := make([]prioritizedClientCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		client, clientError := clientFactory(candidate.config)
		if clientError != nil {
			return nil, fmt.Errorf("initialize llm connection %s: %w", candidate.name, clientError)
		}
		clients = append(clients, prioritizedClientCandidate{name: candidate.name, client: client})
	}
	return &prioritizedChatClient{session: runtimeConfiguration.Session, candidates: clients}, nil
}

func (profiles ConnectionProfiles) orderedConfigurations(
	selection LLMProxySelection,
	runtimeConfiguration RuntimeConfig,
) ([]prioritizedConfigCandidate, error) {
	openAIProfile := profiles.OpenAI
	openAIProfile.BaseURL = strings.TrimSpace(openAIProfile.BaseURL)
	openAIProfile.Credential = strings.TrimSpace(openAIProfile.Credential)
	openAIProfile.Model = strings.TrimSpace(openAIProfile.Model)
	if openAIProfile.Priority <= 0 {
		return nil, fmt.Errorf("%s: %s", FallbackProvider, priorityRequiredMessage)
	}
	if openAIProfile.BaseURL == "" {
		return nil, fmt.Errorf("%s: %s", FallbackProvider, baseURLRequiredMessage)
	}
	if openAIProfile.Model == "" {
		return nil, fmt.Errorf("%s: %s", FallbackProvider, modelRequiredMessage)
	}
	if openAIProfile.MaxCompletionTokens < 0 {
		return nil, fmt.Errorf("%s: %s", FallbackProvider, completionTokensMessage)
	}

	proxyProfile := profiles.LLMProxy
	proxyProfile.BaseURL = strings.TrimSpace(proxyProfile.BaseURL)
	proxyProfile.Credential = strings.TrimSpace(proxyProfile.Credential)
	if proxyProfile.Priority <= 0 {
		return nil, fmt.Errorf("%s: %s", connectionLLMProxy, priorityRequiredMessage)
	}
	if proxyProfile.BaseURL == "" {
		return nil, fmt.Errorf("%s: %s", connectionLLMProxy, baseURLRequiredMessage)
	}
	provider, providerError := NormalizeProvider(proxyProfile.Provider)
	if providerError != nil {
		return nil, providerError
	}
	proxyProfile.Provider = provider
	proxyProfile.Model = strings.TrimSpace(proxyProfile.Model)
	if selectedProvider := strings.TrimSpace(selection.Provider); selectedProvider != "" {
		selectedProvider, selectedProviderError := NormalizeProvider(selectedProvider)
		if selectedProviderError != nil {
			return nil, selectedProviderError
		}
		proxyProfile.Provider = selectedProvider
		proxyProfile.Model = ""
	}
	if selectedModel := strings.TrimSpace(selection.Model); selectedModel != "" {
		proxyProfile.Model = selectedModel
	}
	if proxyProfile.MaxCompletionTokens < 0 {
		return nil, fmt.Errorf("%s: %s", connectionLLMProxy, completionTokensMessage)
	}

	if openAIProfile.Priority == proxyProfile.Priority {
		return nil, errors.New(priorityUniqueMessage)
	}
	if openAIProfile.Credential == "" && proxyProfile.Credential == "" {
		return nil, errors.New(connectionRequiredMessage)
	}

	candidates := make([]prioritizedConfigCandidate, 0, 2)
	if openAIProfile.Credential != "" {
		candidates = append(candidates, prioritizedConfigCandidate{
			name:     FallbackProvider,
			priority: openAIProfile.Priority,
			config: runtimeConfiguration.apply(Config{
				Transport:           TransportOpenAICompatible,
				Provider:            FallbackProvider,
				BaseURL:             openAIProfile.BaseURL,
				APIKey:              openAIProfile.Credential,
				Model:               openAIProfile.Model,
				Effort:              openAIProfile.Effort,
				MaxCompletionTokens: openAIProfile.MaxCompletionTokens,
			}),
		})
	}
	if proxyProfile.Credential != "" {
		candidates = append(candidates, prioritizedConfigCandidate{
			name:     connectionLLMProxy,
			priority: proxyProfile.Priority,
			config: runtimeConfiguration.apply(Config{
				Transport:           TransportLLMProxy,
				Provider:            proxyProfile.Provider,
				BaseURL:             proxyProfile.BaseURL,
				APIKey:              proxyProfile.Credential,
				Model:               proxyProfile.Model,
				Effort:              proxyProfile.Effort,
				MaxCompletionTokens: proxyProfile.MaxCompletionTokens,
			}),
		})
	}
	if len(candidates) == 2 && candidates[0].priority > candidates[1].priority {
		candidates[0], candidates[1] = candidates[1], candidates[0]
	}
	return candidates, nil
}

func (configuration RuntimeConfig) apply(candidate Config) Config {
	if effort := strings.TrimSpace(configuration.Effort); effort != "" {
		candidate.Effort = effort
	}
	if configuration.MaxCompletionTokens > 0 {
		candidate.MaxCompletionTokens = configuration.MaxCompletionTokens
	}
	candidate.HTTPClient = configuration.HTTPClient
	candidate.RequestTimeout = configuration.RequestTimeout
	candidate.RetryAttempts = configuration.RetryAttempts
	candidate.RetryInitialBackoff = configuration.RetryInitialBackoff
	candidate.RetryMaxBackoff = configuration.RetryMaxBackoff
	candidate.RetryBackoffFactor = configuration.RetryBackoffFactor
	return candidate
}

func validateProviderTransport(transport Transport, provider string) error {
	switch transport {
	case TransportOpenAICompatible:
		if provider == FallbackProvider {
			return nil
		}
	case TransportLLMProxy:
		return nil
	}
	return fmt.Errorf("llm provider %q is incompatible with internal transport %q", provider, transport)
}

func normalizeFactoryConfiguration(configuration Config) (Config, error) {
	transport, transportError := parseInternalTransport(string(configuration.Transport))
	if transportError != nil {
		return Config{}, transportError
	}
	provider, providerError := NormalizeProvider(configuration.Provider)
	if providerError != nil {
		return Config{}, providerError
	}
	if providerTransportError := validateProviderTransport(transport, provider); providerTransportError != nil {
		return Config{}, providerTransportError
	}
	configuration.Transport = transport
	configuration.Provider = provider
	configuration.BaseURL = strings.TrimSpace(configuration.BaseURL)
	configuration.APIKey = strings.TrimSpace(configuration.APIKey)
	configuration.Model = strings.TrimSpace(configuration.Model)
	if configuration.Transport == TransportOpenAICompatible && configuration.Model == "" {
		return Config{}, fmt.Errorf("%s: %s", FallbackProvider, modelRequiredMessage)
	}
	return configuration, nil
}

// NewFactory creates the configured chat client.
func NewFactory(configuration Config) (llm.ChatClient, error) {
	normalizedConfiguration, normalizationError := normalizeFactoryConfiguration(configuration)
	if normalizationError != nil {
		return nil, normalizationError
	}
	if normalizedConfiguration.BaseURL == "" {
		return nil, errors.New(baseURLRequiredMessage)
	}
	if normalizedConfiguration.APIKey == "" {
		return nil, errors.New(credentialRequiredMessage)
	}
	switch normalizedConfiguration.Transport {
	case TransportLLMProxy:
		return newProxyChatClient(normalizedConfiguration)
	case TransportOpenAICompatible:
		client, clientError := llm.NewFactory(normalizedConfiguration.toOpenAICompatibleConfig())
		if clientError != nil {
			return nil, clientError
		}
		return openAIChatClient{client: client}, nil
	default:
		return nil, fmt.Errorf("unsupported llm transport %q", normalizedConfiguration.Transport)
	}
}

func (client openAIChatClient) Chat(ctx context.Context, request llm.ChatRequest) (string, error) {
	response, responseError := client.client.Chat(ctx, request)
	if responseError == nil || !errors.Is(responseError, llm.ErrEmptyResponse) {
		return response, responseError
	}
	if contextError := ctx.Err(); contextError != nil {
		return "", fmt.Errorf("openai empty-response recovery cancelled: %w", errors.Join(responseError, contextError))
	}

	recoveryResponse, recoveryError := client.client.Chat(ctx, request)
	if recoveryError != nil {
		return "", fmt.Errorf("openai empty-response recovery failed: %w", errors.Join(responseError, recoveryError))
	}
	return recoveryResponse, nil
}

type reasoningEffortHTTPClient struct {
	client llm.HTTPClient
	effort string
}

func newReasoningEffortHTTPClient(client llm.HTTPClient, effort string) llm.HTTPClient {
	if client == nil {
		client = http.DefaultClient
	}
	return &reasoningEffortHTTPClient{
		client: client,
		effort: strings.TrimSpace(effort),
	}
}

func (c *reasoningEffortHTTPClient) Do(request *http.Request) (*http.Response, error) {
	if c.effort == "" || request == nil || request.Body == nil || request.Method != http.MethodPost {
		return c.client.Do(request)
	}
	bodyBytes, err := io.ReadAll(request.Body)
	_ = request.Body.Close()
	if err != nil {
		return nil, err
	}
	var payload map[string]any
	if err := json.Unmarshal(bodyBytes, &payload); err != nil {
		request.Body = io.NopCloser(bytes.NewReader(bodyBytes))
		return c.client.Do(request)
	}
	payload["reasoning_effort"] = c.effort
	modifiedBytes, err := json.Marshal(payload)
	if err != nil {
		request.Body = io.NopCloser(bytes.NewReader(bodyBytes))
		return c.client.Do(request)
	}
	request.Body = io.NopCloser(bytes.NewReader(modifiedBytes))
	request.ContentLength = int64(len(modifiedBytes))
	return c.client.Do(request)
}

func (configuration Config) toOpenAICompatibleConfig() llm.Config {
	httpClient := configuration.HTTPClient
	if effort := strings.TrimSpace(configuration.Effort); effort != "" {
		httpClient = newReasoningEffortHTTPClient(httpClient, effort)
	}
	return llm.Config{
		BaseURL:             strings.TrimSpace(configuration.BaseURL),
		APIKey:              configuration.APIKey,
		Model:               configuration.Model,
		MaxCompletionTokens: configuration.MaxCompletionTokens,
		HTTPClient:          httpClient,
		RequestTimeout:      configuration.RequestTimeout,
		RetryAttempts:       configuration.RetryAttempts,
		RetryInitialBackoff: configuration.RetryInitialBackoff,
		RetryMaxBackoff:     configuration.RetryMaxBackoff,
		RetryBackoffFactor:  configuration.RetryBackoffFactor,
	}
}

func newProxyChatClient(configuration Config) (llm.ChatClient, error) {
	timeout := configuration.RequestTimeout
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	proxyConfiguration, configurationError := llmproxyclient.NewConfig(llmproxyclient.ConfigInput{
		BaseURL:  strings.TrimSpace(configuration.BaseURL),
		Secret:   configuration.APIKey,
		Provider: strings.TrimSpace(configuration.Provider),
	})
	if configurationError != nil {
		return nil, fmt.Errorf("initialize llm proxy client: %w", configurationError)
	}
	httpClient := configuration.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: timeout}
	}
	client, clientError := llmproxyclient.NewClient(proxyConfiguration, credentialSafeHTTPClient{client: httpClient, credential: configuration.APIKey})
	if clientError != nil {
		return nil, fmt.Errorf("initialize llm proxy client: %w", clientError)
	}
	return proxyChatClient{
		client:                client,
		model:                 strings.TrimSpace(configuration.Model),
		effort:                strings.TrimSpace(configuration.Effort),
		maxCompletionTokens:   configuration.MaxCompletionTokens,
		requestTimeoutSeconds: int(timeout / time.Second),
	}, nil
}

func (client proxyChatClient) Chat(ctx context.Context, request llm.ChatRequest) (string, error) {
	if request.ResponseFormat != nil {
		return "", errors.New("llm proxy client does not support response_format")
	}
	messages := make([]llmproxyclient.MessageInput, 0, len(request.Messages))
	for _, message := range request.Messages {
		messages = append(messages, llmproxyclient.MessageInput{
			Role:    message.Role,
			Content: message.Content,
		})
	}
	model := strings.TrimSpace(request.Model)
	if model == "" {
		model = client.model
	}
	var reasoningEffort *string
	if client.effort != "" {
		reasoningEffort = &client.effort
	}
	maxTokens := request.MaxTokens
	if maxTokens <= 0 {
		maxTokens = client.maxCompletionTokens
	}
	proxyRequest, requestError := llmproxyclient.NewMessagesRequest(llmproxyclient.MessagesRequestInput{
		Messages:              messages,
		Model:                 model,
		ReasoningEffort:       reasoningEffort,
		WebSearch:             false,
		MaxTokens:             positiveIntPointer(maxTokens),
		RequestTimeoutSeconds: &client.requestTimeoutSeconds,
	})
	if requestError != nil {
		return "", fmt.Errorf("build llm proxy request: %w", requestError)
	}
	response, responseError := client.client.PostMessages(ctx, proxyRequest)
	if responseError != nil {
		return "", fmt.Errorf("send llm proxy request: %w", responseError)
	}
	return strings.TrimSpace(response), nil
}

func (client prioritizedChatClient) Chat(ctx context.Context, request llm.ChatRequest) (string, error) {
	attemptErrors := make([]error, 0, len(client.candidates))
	for _, candidate := range client.session.order(client.candidates) {
		response, responseError := candidate.client.Chat(ctx, request)
		if responseError == nil {
			client.session.recordResponse(candidate.name)
			return response, nil
		}
		attemptError := fmt.Errorf("%s: %w", candidate.name, responseError)
		if contextError := ctx.Err(); contextError != nil {
			return "", fmt.Errorf("llm connection attempt cancelled: %w", attemptError)
		}
		attemptErrors = append(attemptErrors, attemptError)
		if connectionDidNotRespond(responseError) {
			if noticeError := client.session.recordNoResponse(candidate.name, client.candidates); noticeError != nil {
				attemptErrors = append(attemptErrors, noticeError)
			}
		}
	}
	return "", fmt.Errorf("all llm connections failed: %w", errors.Join(attemptErrors...))
}

func positiveIntPointer(value int) *int {
	if value <= 0 {
		return nil
	}
	return &value
}
