package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
)

type Config struct {
	UpstreamBase     string
	OutputModalities []string
}

type OmniProxy struct {
	cfg    Config
	proxy  *httputil.ReverseProxy
	target *url.URL
}

type StreamChunk struct {
	Created    int64  `json:"created"`
	Model      string `json:"model"`
	Content    string `json:"content"`
	LastOne    bool   `json:"lastOne"`
	SessionID  string `json:"session_id"`
	Choices    []struct {
		Index        int    `json:"index"`
		FinishReason string `json:"finish_reason"`
		Delta        struct {
			Role    string `json:"role"`
			Content string `json:"content"`
			Type    string `json:"type"`
		} `json:"delta"`
	} `json:"choices"`
}

func NewOmniProxy(cfg Config) (*OmniProxy, error) {
	if cfg.UpstreamBase == "" {
		cfg.UpstreamBase = "https://api.longcat.chat/openai"
	}

	target, err := url.Parse(cfg.UpstreamBase)
	if err != nil {
		return nil, err
	}

	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Director = func(req *http.Request) {
		req.URL.Scheme = target.Scheme
		req.URL.Host = target.Host
		req.Host = target.Host
		req.URL.Path = singleJoiningSlash(target.Path, req.URL.Path)
		req.URL.RawQuery = joinQuery(target.RawQuery, req.URL.RawQuery)
	}

	proxy.ModifyResponse = func(resp *http.Response) error {
		if !strings.Contains(resp.Header.Get("content-type"), "text/event-stream") {
			return nil
		}
		return fixStreamResponse(resp)
	}

	return &OmniProxy{cfg: cfg, proxy: proxy, target: target}, nil
}

func fixStreamResponse(resp *http.Response) error {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	resp.Body.Close()

	var chunks []string
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	var prevContent string
	var firstChunk = true

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}

		data := strings.TrimPrefix(line, "data:")
		data = strings.TrimSpace(data)

		if data == "[DONE]" {
			chunks = append(chunks, "data: [DONE]\n\n")
			continue
		}

		fixed, newContent := fixChunk(data, prevContent, firstChunk)
		if fixed != "" {
			chunks = append(chunks, "data: "+fixed+"\n\n")
			if newContent != "" {
				prevContent = newContent
			}
			firstChunk = false
		}
	}

	newBody := strings.Join(chunks, "")
	resp.Body = io.NopCloser(strings.NewReader(newBody))
	resp.ContentLength = int64(len(newBody))
	resp.Header.Set("content-length", strconv.FormatInt(int64(len(newBody)), 10))
	return nil
}

func fixChunk(data, prevContent string, firstChunk bool) (string, string) {
	data = tryFixBrokenJSON(data)

	var chunk StreamChunk
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		return "", ""
	}

	if len(chunk.Choices) == 0 {
		return "", ""
	}

	choice := chunk.Choices[0]
	cumulative := choice.Delta.Content

	if chunk.LastOne || choice.FinishReason == "stop" {
		return `{"choices":[{"delta":{},"index":0,"finish_reason":"stop"}]}`, ""
	}

	if cumulative == "" {
		return "", ""
	}

	var delta string
	if firstChunk {
		delta = cumulative
	} else {
		if len(cumulative) > len(prevContent) {
			delta = cumulative[len(prevContent):]
		}
	}

	if delta == "" {
		return "", cumulative
	}

	fixed := map[string]any{
		"choices": []any{
			map[string]any{
				"delta": map[string]any{
					"role":    choice.Delta.Role,
					"content": delta,
				},
				"index":         choice.Index,
				"finish_reason": nil,
			},
		},
	}

	b, err := json.Marshal(fixed)
	if err != nil {
		return "", cumulative
	}
	return string(b), cumulative
}

func tryFixBrokenJSON(data string) string {
	openBraces := strings.Count(data, "{")
	closeBraces := strings.Count(data, "}")
	openBrackets := strings.Count(data, "[")
	closeBrackets := strings.Count(data, "]")

	for openBraces > closeBraces {
		data += "}"
		closeBraces++
	}
	for openBrackets > closeBrackets {
		data += "]"
		closeBrackets++
	}

	return data
}

func (p *OmniProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Path == "/v1/models" {
		p.handleModels(w)
		return
	}

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		ct := r.Header.Get("content-type")
		if strings.Contains(ct, "application/json") {
			bodyBytes, err := io.ReadAll(r.Body)
			_ = r.Body.Close()
			if err == nil && len(bodyBytes) > 0 {
				updated, err := p.rewriteJSON(bodyBytes)
				if err == nil {
					r.Body = io.NopCloser(bytes.NewReader(updated))
					r.ContentLength = int64(len(updated))
					r.Header.Set("content-length", strconv.FormatInt(int64(len(updated)), 10))
					r.Header.Set("content-type", "application/json")
				} else {
					w.Header().Set("content-type", "application/json; charset=utf-8")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":"Invalid JSON body","message":"` + escapeJSON(err.Error()) + `"}`))
					return
				}
			} else {
				r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			}
		}
	}

	p.proxy.ServeHTTP(w, r)
}

func (p *OmniProxy) handleModels(w http.ResponseWriter) {
	resp := map[string]any{
		"object": "list",
		"data": []any{
			map[string]any{
				"id":       "LongCat-Flash-Omni-2603",
				"object":   "model",
				"owned_by": "openai",
			},
		},
	}
	b, _ := json.Marshal(resp)
	w.Header().Set("content-type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

func (p *OmniProxy) rewriteJSON(body []byte) ([]byte, error) {
	var data map[string]any
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}

	model, _ := data["model"].(string)
	omni := isOmniModel(model)

	if omni {
		if msgs, ok := data["messages"].([]any); ok {
			data["messages"] = normalizeMessages(msgs, p.cfg)
		}
		if len(p.cfg.OutputModalities) > 0 {
			if _, exists := data["output_modalities"]; !exists {
				data["output_modalities"] = stringSliceToAny(p.cfg.OutputModalities)
			}
		}
		if isStreamRequest(data) {
			ensureStreamUsage(data)
		}
	}

	out, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func isStreamRequest(data map[string]any) bool {
	if v, ok := data["stream"].(bool); ok {
		return v
	}
	return false
}

func ensureStreamUsage(data map[string]any) {
	if so, ok := data["stream_options"].(map[string]any); ok {
		so["include_usage"] = true
		return
	}
	data["stream_options"] = map[string]any{
		"include_usage": true,
	}
}

func normalizeMessages(messages []any, cfg Config) []any {
	normalized := make([]any, 0, len(messages))

	for _, raw := range messages {
		msg, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		role, _ := msg["role"].(string)

		switch role {
		case "system":
			normalized = append(normalized, map[string]any{
				"role":    "system",
				"content": toTextArray(joinTextParts(extractAllPossibleText(msg["content"]))),
			})
		case "user":
			normalized = append(normalized, map[string]any{
				"role":    "user",
				"content": normalizeUserContent(msg["content"]),
			})
		case "assistant":
			normalized = append(normalized, map[string]any{
				"role":    "system", // 神经美团不能用assistant身份传回去，只能用system或user，后续如果改了这里要改回来
				"content": normalizeAssistantContentStrict(msg["content"]),
			})
		default:
			normalized = append(normalized, map[string]any{
				"role":    "user",
				"content": toTextArray(joinTextParts(extractAllPossibleText(msg["content"]))),
			})
		}
	}

	return normalized
}

func normalizeAssistantContentStrict(content any) []any {
	// 文档要求 assistant 只支持文本模态，强制过滤为 text 数组。
	text := joinTextParts(extractAllPossibleText(content))
	return toTextArray(text)
}

func normalizeUserContent(content any) []any {
	switch v := content.(type) {
	case string:
		return toTextArray(v)
	case []any:
		out := make([]any, 0, len(v))
		for _, item := range v {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			typ, _ := m["type"].(string)
			switch typ {
			case "text":
				if s, ok := m["text"].(string); ok {
					out = append(out, map[string]any{"type": "text", "text": s})
				}
			case "image_url":
				if converted := convertOpenAIImageURL(m); converted != nil {
					out = append(out, converted)
				}
			case "input_image":
				if normalized := normalizeExistingLongCatImage(m); normalized != nil {
					out = append(out, normalized)
				}
			default:
				out = append(out, m)
			}
		}
		return out
	default:
		return toTextArray("")
	}
}

func convertOpenAIImageURL(m map[string]any) map[string]any {
	raw, ok := m["image_url"].(map[string]any)
	if !ok {
		return nil
	}
	urlStr, _ := raw["url"].(string)
	if urlStr == "" {
		return nil
	}
	if strings.HasPrefix(urlStr, "data:image/") {
		if idx := strings.Index(urlStr, "base64,"); idx >= 0 {
			base64Data := urlStr[idx+7:]
			return map[string]any{
				"type": "input_image",
				"input_image": map[string]any{
					"type": "base64",
					"data": []any{base64Data},
				},
			}
		}
	}
	if strings.HasPrefix(urlStr, "http://") || strings.HasPrefix(urlStr, "https://") {
		return map[string]any{
			"type": "input_image",
			"input_image": map[string]any{
				"type": "url",
				"data": []any{urlStr},
			},
		}
	}
	return nil
}

func normalizeExistingLongCatImage(m map[string]any) map[string]any {
	img, ok := m["input_image"].(map[string]any)
	if !ok {
		return nil
	}
	imgType, _ := img["type"].(string)
	data := img["data"]

	makeObj := func(t string, arr []any) map[string]any {
		out := map[string]any{
			"type": "input_image",
			"input_image": map[string]any{
				"type": t,
				"data": arr,
			},
		}
		if ts, ok := img["image_timesecond"].(float64); ok {
			out["input_image"].(map[string]any)["image_timesecond"] = ts
		}
		return out
	}

	switch imgType {
	case "base64", "url":
		switch v := data.(type) {
		case string:
			if v != "" {
				return makeObj(imgType, []any{v})
			}
		case []any:
			filtered := make([]any, 0, len(v))
			for _, it := range v {
				if s, ok := it.(string); ok && s != "" {
					filtered = append(filtered, s)
				}
			}
			if len(filtered) > 0 {
				return makeObj(imgType, filtered)
			}
		}
	}

	return nil
}

func extractAllPossibleText(content any) []string {
	parts := []string{}
	switch v := content.(type) {
	case string:
		parts = append(parts, v)
	case []any:
		for _, item := range v {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if s, ok := m["text"].(string); ok && s != "" {
				parts = append(parts, s)
				continue
			}
			if s, ok := m["transcript"].(string); ok && s != "" {
				parts = append(parts, s)
				continue
			}
		}
	}
	return parts
}

func joinTextParts(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "\n")
}

func toTextArray(text string) []any {
	return []any{
		map[string]any{
			"type": "text",
			"text": text,
		},
	}
}

func isOmniModel(model string) bool {
	if model == "" {
		return false
	}
	return strings.Contains(strings.ToLower(model), "omni")
}

func singleJoiningSlash(a, b string) string {
	aslash := strings.HasSuffix(a, "/")
	bslash := strings.HasPrefix(b, "/")
	switch {
	case aslash && bslash:
		return a + b[1:]
	case !aslash && !bslash:
		return a + "/" + b
	}
	return a + b
}

func joinQuery(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "&" + b
}

func stringSliceToAny(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}

func escapeJSON(s string) string {
	b, _ := json.Marshal(s)
	if len(b) >= 2 {
		return string(b[1 : len(b)-1])
	}
	return s
}
