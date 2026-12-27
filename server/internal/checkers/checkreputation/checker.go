// Package checkreputation provides a check that tells whether a page is on a
// list of dangerous sites (malware, phishing, unwanted software): Google Web
// Risk, or VirusTotal on a self-hosted server.
package checkreputation

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	checkconfig "github.com/fclairamb/solidping/server/internal/checkers/checkreputation/config"
	"github.com/fclairamb/solidping/server/internal/version"
)

// Output keys of this checker.
const (
	outputKeyProvider     = "provider"
	outputKeyThreatTypes  = "threat_types"
	outputKeyExpireTime   = "expire_time"
	outputKeyMalicious    = "malicious"
	outputKeySuspicious   = "suspicious"
	outputKeyEnginesTotal = "engines_total"
	outputKeyAnalysisDate = "analysis_date"
	outputKeyReportURL    = "report_url"
	outputKeyRefresh      = "new_analysis"
)

// The APIs. Not configurable: tests override the checker's fields.
const (
	defaultWebRiskURL    = "https://webrisk.googleapis.com"
	defaultVirusTotalURL = "https://www.virustotal.com"

	virusTotalReportURL = "https://www.virustotal.com/gui/url/"

	// advisoryURL is the page Google's rules require a warning to link to.
	advisoryURL = "https://docs.cloud.google.com/web-risk/docs/advisory"

	headerGoogleKey     = "X-Goog-Api-Key"
	headerVirusTotalKey = "x-apikey"
)

// maxResponseBytes caps an API answer. A VirusTotal URL report with the
// verdict of every engine stays well under it.
const maxResponseBytes = checkerdef.MaxPayloadBytes

// analysisMaxAge is how old a VirusTotal analysis may be before the run asks
// for a new one.
const analysisMaxAge = 24 * time.Hour

// maxDetail caps the provider's own text copied into the output.
const maxDetail = 300

var errResponseTooLarge = errors.New("the answer is too large")

// ReputationChecker implements checkerdef.Checker.
type ReputationChecker struct {
	webRiskURL    string
	virusTotalURL string
}

// Type returns the check type identifier.
func (c *ReputationChecker) Type() checkerdef.CheckType {
	return checkerdef.CheckTypeReputation
}

// Validate checks the configuration offline.
func (c *ReputationChecker) Validate(spec *checkerdef.CheckSpec) error {
	return checkconfig.ValidateSpec(spec)
}

// Execute looks the page up. A provider that cannot be asked is a warning:
// "we could not check" must never open a "your site is dangerous" incident.
func (c *ReputationChecker) Execute(ctx context.Context, config checkerdef.Config) (*checkerdef.Result, error) {
	cfg, err := checkerdef.AssertConfig[*ReputationConfig](config)
	if err != nil {
		return nil, err
	}

	run := &lookup{
		cfg:   cfg,
		start: time.Now(),
		output: map[string]any{
			checkerdef.OutputKeyURL: cfg.URL,
			outputKeyProvider:       cfg.EffectiveProvider(),
		},
		// Redirects are not followed: the key header would follow them.
		client: &http.Client{
			Timeout:   cfg.ResolveTimeout(),
			Transport: checkerdef.HTTPTransportFor(ctx, false),
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}

	if cfg.EffectiveProvider() == checkconfig.ProviderVirusTotal {
		return run.virusTotal(ctx, orDefault(c.virusTotalURL, defaultVirusTotalURL)), nil
	}

	return run.webRisk(ctx, orDefault(c.webRiskURL, defaultWebRiskURL)), nil
}

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}

	return value
}

// lookup is one run.
type lookup struct {
	cfg    *ReputationConfig
	client *http.Client
	output map[string]any
	start  time.Time
}

// verdict ends the run with a message.
func (l *lookup) verdict(status checkerdef.Status, message string) *checkerdef.Result {
	l.output[checkerdef.OutputKeyMessage] = l.mask(message)

	return &checkerdef.Result{Status: status, Duration: time.Since(l.start), Output: l.output}
}

// failed ends the run with an error.
func (l *lookup) failed(status checkerdef.Status, message string) *checkerdef.Result {
	l.output[checkerdef.OutputKeyError] = l.mask(message)

	return &checkerdef.Result{Status: status, Duration: time.Since(l.start), Output: l.output}
}

// mask removes the key from a text: what a provider or the network stack says
// is stored with the result.
func (l *lookup) mask(text string) string {
	if l.cfg.APIKey == "" {
		return text
	}

	return strings.ReplaceAll(text, l.cfg.APIKey, "***")
}

// call runs one request and returns its status and capped body.
func (l *lookup) call(
	ctx context.Context, method, target, keyHeader string, form url.Values,
) (int, []byte, error) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}

	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return 0, nil, fmt.Errorf("create request: %w", err)
	}

	req.Header.Set("Accept", "application/json")
	req.Header.Set(keyHeader, l.cfg.APIKey)

	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}

	if version.UserAgent != "" {
		req.Header.Set("User-Agent", version.UserAgent)
	}

	resp, err := l.client.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("request failed: %w", err)
	}

	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("read response: %w", err)
	}

	if len(data) > maxResponseBytes {
		return resp.StatusCode, nil, errResponseTooLarge
	}

	return resp.StatusCode, data, nil
}

// apiError is the error body of both providers: Google has status and
// message, VirusTotal code and message.
type apiError struct {
	Error struct {
		Code    any    `json:"code"`
		Status  string `json:"status"`
		Message string `json:"message"`
	} `json:"error"`
}

// describeError is the provider's answer as text: its status (or code) and
// message, never the whole body.
func (l *lookup) describeError(code int, body []byte) string {
	text := fmt.Sprintf("HTTP %d", code)

	var parsed apiError
	if json.Unmarshal(body, &parsed) != nil {
		return text
	}

	status := parsed.Error.Status
	if status == "" {
		status, _ = parsed.Error.Code.(string)
	}

	detail := strings.TrimSpace(strings.Join([]string{status, parsed.Error.Message}, " "))
	if detail == "" {
		return text
	}

	detail = l.mask(detail)
	if len(detail) > maxDetail {
		detail = detail[:maxDetail]
	}

	return text + ": " + detail
}

// refused reports whether an answer means that only the user can fix it.
func refused(code int, google bool) bool {
	return code == http.StatusUnauthorized || code == http.StatusForbidden ||
		(google && code == http.StatusBadRequest)
}

// threatNames are the words Google's rules allow for a listing: uncertain.
var threatNames = map[string]string{ //nolint:gochecknoglobals // read-only lookup table
	"MALWARE":            "possible malware",
	"SOCIAL_ENGINEERING": "possible phishing",
	"UNWANTED_SOFTWARE":  "possible unwanted software",
}

// webRiskAnswer is the answer of uris:search for a listed page.
type webRiskAnswer struct {
	ThreatTypes []string `json:"threatTypes"`
	ExpireTime  string   `json:"expireTime"`
}

// webRisk asks Google Web Risk.
func (l *lookup) webRisk(ctx context.Context, base string) *checkerdef.Result {
	query := url.Values{}
	query.Set("uri", l.cfg.URL)
	query["threatTypes"] = []string{"MALWARE", "SOCIAL_ENGINEERING", "UNWANTED_SOFTWARE"}

	code, body, err := l.call(ctx, http.MethodGet,
		base+"/v1/uris:search?"+query.Encode(), headerGoogleKey, nil)
	if err != nil {
		return l.failed(checkerdef.StatusWarning, "could not check: "+err.Error())
	}

	if code != http.StatusOK {
		if refused(code, true) {
			return l.failed(checkerdef.StatusError,
				"Google Web Risk refused the lookup, check the API key, the API and billing ("+
					l.describeError(code, body)+")")
		}

		return l.failed(checkerdef.StatusWarning, "could not check: "+l.describeError(code, body))
	}

	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil || fields == nil {
		return l.failed(checkerdef.StatusWarning, "could not check: the answer is not a Web Risk answer")
	}

	if len(fields) == 0 {
		return l.verdict(checkerdef.StatusUp, l.cfg.Host()+" is on no list")
	}

	var threat webRiskAnswer
	if json.Unmarshal(fields["threat"], &threat) != nil || len(threat.ThreatTypes) == 0 {
		return l.failed(checkerdef.StatusWarning, "could not check: the answer is not a Web Risk answer")
	}

	l.output[outputKeyThreatTypes] = threat.ThreatTypes

	if threat.ExpireTime != "" {
		l.output[outputKeyExpireTime] = threat.ExpireTime
	}

	return l.verdict(checkerdef.StatusDown, fmt.Sprintf(
		"%s may be unsafe: Google lists it for %s. Advisory provided by Google: %s",
		l.cfg.Host(), joinThreats(threat.ThreatTypes), advisoryURL))
}

// joinThreats words a list of threat types: "a", "a and b", "a, b and c".
func joinThreats(types []string) string {
	names := make([]string, 0, len(types))

	for _, threatType := range types {
		name, ok := threatNames[threatType]
		if !ok {
			name = "a possible threat"
		}

		names = append(names, name)
	}

	if len(names) == 1 {
		return names[0]
	}

	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// virusTotalAnswer is the part of a URL object the check reads.
//
//nolint:tagliatelle // VirusTotal API field names
type virusTotalAnswer struct {
	Data struct {
		Attributes struct {
			Stats        map[string]int `json:"last_analysis_stats"`
			AnalysisDate int64          `json:"last_analysis_date"`
		} `json:"attributes"`
	} `json:"data"`
}

// virusTotal judges the last stored analysis of the URL, and asks for a new
// one when there is none or it is old, without waiting for it.
func (l *lookup) virusTotal(ctx context.Context, base string) *checkerdef.Result {
	identifier := base64.RawURLEncoding.EncodeToString([]byte(l.cfg.URL))
	l.output[outputKeyReportURL] = virusTotalReportURL + identifier

	code, body, err := l.call(ctx, http.MethodGet,
		base+"/api/v3/urls/"+identifier, headerVirusTotalKey, nil)
	if err != nil {
		return l.failed(checkerdef.StatusWarning, "could not check: "+err.Error())
	}

	switch {
	case code == http.StatusNotFound:
		return l.firstAnalysis(ctx, base)
	case refused(code, false):
		return l.failed(checkerdef.StatusError,
			"VirusTotal refused the API key ("+l.describeError(code, body)+")")
	case code != http.StatusOK:
		return l.failed(checkerdef.StatusWarning, "could not check: "+l.describeError(code, body))
	}

	var answer virusTotalAnswer
	if json.Unmarshal(body, &answer) != nil || answer.Data.Attributes.Stats == nil {
		return l.failed(checkerdef.StatusWarning, "could not check: the answer is not a VirusTotal report")
	}

	attributes := answer.Data.Attributes
	// A URL submitted and not analyzed yet has no date: there is no analysis.
	if attributes.AnalysisDate == 0 {
		return l.firstAnalysis(ctx, base)
	}

	analyzed := time.Unix(attributes.AnalysisDate, 0).UTC()
	if time.Since(analyzed) > analysisMaxAge {
		l.requestAnalysis(ctx, base+"/api/v3/urls/"+identifier+"/analyse", nil) //nolint:misspell // VirusTotal path
	}

	return l.judge(attributes.Stats, analyzed)
}

// judge grades the counts of an analysis.
func (l *lookup) judge(stats map[string]int, analyzed time.Time) *checkerdef.Result {
	total := 0
	for _, count := range stats {
		total += count
	}

	malicious, suspicious := stats["malicious"], stats["suspicious"]

	l.output[outputKeyMalicious] = malicious
	l.output[outputKeySuspicious] = suspicious
	l.output[outputKeyEnginesTotal] = total
	l.output[outputKeyAnalysisDate] = analyzed.Format(time.RFC3339)

	host := l.cfg.Host()

	switch {
	case malicious >= l.cfg.EffectiveMinDetections():
		return l.verdict(checkerdef.StatusDown, fmt.Sprintf(
			"%s may be unsafe: %d of %d VirusTotal engines flag it.", host, malicious, total))
	case malicious > 0:
		return l.verdict(checkerdef.StatusWarning, fmt.Sprintf(
			"%s may be unsafe: %d of %d VirusTotal engines flag it.", host, malicious, total))
	case suspicious > 0:
		return l.verdict(checkerdef.StatusWarning, fmt.Sprintf(
			"%s may be unsafe: %d of %d VirusTotal engines find it suspicious.", host, suspicious, total))
	default:
		return l.verdict(checkerdef.StatusUp, fmt.Sprintf(
			"none of %d VirusTotal engines flags %s", total, host))
	}
}

// firstAnalysis is the verdict of a URL VirusTotal has no analysis of.
func (l *lookup) firstAnalysis(ctx context.Context, base string) *checkerdef.Result {
	form := url.Values{}
	form.Set("url", l.cfg.URL)

	if !l.requestAnalysis(ctx, base+"/api/v3/urls", form) {
		return l.verdict(checkerdef.StatusWarning,
			"VirusTotal has no analysis of this page yet, and asking for one failed")
	}

	return l.verdict(checkerdef.StatusWarning, "first analysis requested")
}

// requestAnalysis asks for a new analysis and notes the outcome in the output.
// It never changes the status.
func (l *lookup) requestAnalysis(ctx context.Context, target string, form url.Values) bool {
	code, body, err := l.call(ctx, http.MethodPost, target, headerVirusTotalKey, form)

	switch {
	case err != nil:
		l.output[outputKeyRefresh] = l.mask("request failed: " + err.Error())
	case code < http.StatusOK || code >= http.StatusMultipleChoices:
		l.output[outputKeyRefresh] = l.mask("refused: " + l.describeError(code, body))
	default:
		l.output[outputKeyRefresh] = "requested"

		return true
	}

	return false
}
