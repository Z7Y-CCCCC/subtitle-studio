package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	groqURL    = "https://api.groq.com/openai/v1"
	groqChat   = "openai/gpt-oss-20b"
	groqASR    = "whisper-large-v3"
	openAIURL  = "https://api.openai.com/v1"
	openAIChat = "gpt-4o-mini"
	openAIASR  = "whisper-1"
)

type serviceProfile struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	URL   string `json:"url"`
	Model string `json:"model"`
}

type serviceRecord struct {
	serviceProfile
	Sealed string `json:"credential,omitempty"`
}

type serviceVault struct {
	Groq   string          `json:"groq,omitempty"`
	OpenAI string          `json:"openai,omitempty"`
	Custom []serviceRecord `json:"custom,omitempty"`
}

type servicesState struct {
	mu      sync.Mutex
	testing bool
	check   func(context.Context, string, string, string, string) error
}

type serviceInput struct {
	Kind  string `json:"kind"`
	ID    string `json:"id,omitempty"`
	Key   string `json:"key,omitempty"`
	Name  string `json:"name,omitempty"`
	URL   string `json:"url,omitempty"`
	Model string `json:"model,omitempty"`
}

func vaultPath(root string) string { return filepath.Join(root, "model-services.json") }

func readVault(root string) (serviceVault, error) {
	var out serviceVault
	data, err := os.ReadFile(vaultPath(root))
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil || len(data) > 65536 || json.Unmarshal(data, &out) != nil {
		return out, errors.New("无法读取模型配置。请检查本机应用数据目录。")
	}
	return out, nil
}

func writeVault(root string, v serviceVault) error {
	if os.MkdirAll(root, 0700) != nil {
		return errors.New("无法写入模型配置。")
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(root, ".models-*.tmp")
	if err != nil {
		return errors.New("无法写入模型配置。")
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	cerr := f.Close()
	if err != nil || cerr != nil || os.Rename(f.Name(), vaultPath(root)) != nil {
		return errors.New("无法保存模型配置。")
	}
	return nil
}

func protectKey(key string) (string, error) {
	if key == "" {
		return "", nil
	}
	b := []byte(key)
	in := windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
	var out windows.DataBlob
	if windows.CryptProtectData(&in, nil, nil, 0, nil, 1, &out) != nil || out.Data == nil {
		return "", errors.New("Windows 无法加密保存 API Key。")
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	return base64.StdEncoding.EncodeToString(unsafe.Slice(out.Data, out.Size)), nil
}
func unprotectKey(sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	b, e := base64.StdEncoding.DecodeString(sealed)
	if e == nil && len(b) > 0 {
		in := windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
		var out windows.DataBlob
		if windows.CryptUnprotectData(&in, nil, nil, 0, nil, 1, &out) == nil && out.Data != nil {
			defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
			return string(unsafe.Slice(out.Data, out.Size)), nil
		}
	}
	return "", errors.New("Windows 无法解密 API Key，请重新配置该服务。")
}

func builtIn(v serviceVault, kind string) (string, error) {
	if kind == "groq" {
		if v.Groq != "" {
			return unprotectKey(v.Groq)
		}
		return strings.TrimSpace(os.Getenv("GROQ_API_KEY")), nil
	}
	if kind == "openai" {
		if v.OpenAI != "" {
			return unprotectKey(v.OpenAI)
		}
		return strings.TrimSpace(os.Getenv("OPENAI_API_KEY")), nil
	}
	return "", nil
}

func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func normalizeAPI(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, e := url.Parse(raw)
	if e != nil || len(raw) > 350 || u.Hostname() == "" || u.User != nil || u.Fragment != "" ||
		u.RawQuery != "" || u.ForceQuery || u.Opaque != "" || u.RawPath != "" || strings.ContainsAny(raw, "\r\n\t\\ ") ||
		(u.Scheme != "https" && (u.Scheme != "http" || !loopbackHost(u.Hostname()))) {
		return "", errors.New("请输入 HTTPS API 地址；本机服务可用 http://127.0.0.1。")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.Path = strings.TrimSuffix(u.Path, "/chat/completions")
	if u.Path == "" {
		u.Path = "/v1"
	}
	return u.String(), nil
}

var modelID = regexp.MustCompile("^[A-Za-z0-9_.:/@+-]{1,140}$")

func (s *Studio) saveService(ctx context.Context, input serviceInput) (string, error) {
	input.Key = strings.TrimSpace(input.Key)
	if len(input.Key) > 4096 || strings.ContainsAny(input.Key, "\r\n\x00") {
		return "", errors.New("API Key 格式有误，请重新复制。")
	}
	s.services.mu.Lock()
	if s.services.testing {
		s.services.mu.Unlock()
		return "", errors.New("已有连接测试正在进行。")
	}
	v, e := readVault(s.root)
	if e != nil {
		s.services.mu.Unlock()
		return "", e
	}
	s.services.testing = true
	s.services.mu.Unlock()
	defer func() { s.services.mu.Lock(); s.services.testing = false; s.services.mu.Unlock() }()

	var p serviceRecord
	base, model, asr, key := groqURL, groqChat, groqASR, input.Key
	switch input.Kind {
	case "groq", "openai":
		if input.Kind == "openai" {
			base, model, asr = openAIURL, openAIChat, openAIASR
		}
		if key == "" {
			key, e = builtIn(v, input.Kind)
			if e != nil {
				return "", e
			}
		}
		if key == "" {
			return "", errors.New("请先粘贴 API Key。")
		}
	case "custom":
		input.Name = strings.TrimSpace(input.Name)
		if len([]rune(input.Name)) == 0 || len([]rune(input.Name)) > 40 || strings.ContainsAny(input.Name, "\r\n\t\x00") {
			return "", errors.New("请输入 1–40 个字符的模型名称。")
		}
		base, e = normalizeAPI(input.URL)
		if e != nil {
			return "", e
		}
		model = strings.TrimSpace(input.Model)
		if !modelID.MatchString(model) {
			return "", errors.New("请输入服务提供的模型 ID。")
		}
		asr = ""
		p.serviceProfile = serviceProfile{Name: input.Name, URL: base, Model: model, ID: "custom-" + token()[:12]}
		if input.ID != "" {
			var existing *serviceRecord
			for i := range v.Custom {
				if v.Custom[i].ID == input.ID {
					existing = &v.Custom[i]
					break
				}
			}
			if existing == nil {
				return "", errors.New("未找到要编辑的模型。")
			}
			p.ID = existing.ID
			// A stored key can only be reused for the same normalized API address.
			if key == "" && base == existing.URL {
				key, e = unprotectKey(existing.Sealed)
				if e != nil {
					return "", e
				}
			}
		} else if len(v.Custom) >= 24 {
			return "", errors.New("最多添加 24 个自定义模型。")
		}
	default:
		return "", errors.New("请选择服务类型。")
	}
	verify := s.services.check
	if verify == nil {
		verify = verifyModel
	}
	if e = verify(ctx, base, model, asr, key); e != nil {
		return "", e
	}
	if ctx.Err() != nil {
		return "", errors.New("已取消连接测试。")
	}
	sealed, e := protectKey(key)
	if e != nil {
		return "", e
	}
	id := input.Kind
	switch input.Kind {
	case "groq":
		v.Groq = sealed
	case "openai":
		v.OpenAI = sealed
	case "custom":
		id = p.ID
		p.Sealed = sealed
		found := false
		for i := range v.Custom {
			if v.Custom[i].ID == id {
				v.Custom[i] = p
				found = true
				break
			}
		}
		if !found {
			v.Custom = append(v.Custom, p)
		}
	}
	s.services.mu.Lock()
	defer s.services.mu.Unlock()
	if e = writeVault(s.root, v); e != nil {
		return "", e
	}
	return id, nil
}

func (s *Studio) removeService(id string) error {
	s.services.mu.Lock()
	defer s.services.mu.Unlock()
	if s.services.testing {
		return errors.New("请等待当前连接测试完成。")
	}
	v, e := readVault(s.root)
	if e != nil {
		return e
	}
	switch id {
	case "groq":
		v.Groq = ""
	case "openai":
		v.OpenAI = ""
	default:
		found := false
		for i := range v.Custom {
			if v.Custom[i].ID == id {
				v.Custom = append(v.Custom[:i], v.Custom[i+1:]...)
				found = true
				break
			}
		}
		if !found {
			return errors.New("未找到该模型。")
		}
	}
	return writeVault(s.root, v)
}

func (s *Studio) fillService(c *jobConfig) error {
	s.services.mu.Lock()
	defer s.services.mu.Unlock()
	if (c.ASR == "local") && (c.Translate == "bundled") {
		return nil
	}
	v, e := readVault(s.root)
	if e != nil {
		return e
	}
	if c.ASR != "local" {
		c.ASRToken, e = builtIn(v, c.ASR)
		if e != nil {
			return e
		}
		if c.ASRToken == "" {
			return errors.New("所选识别服务尚未配置。请打开「管理模型」。")
		}
	}
	switch c.Translate {
	case "bundled":
	case "groq", "openai":
		c.TRToken, e = builtIn(v, c.Translate)
		if e != nil {
			return e
		}
		if c.TRToken == "" {
			return errors.New("所选翻译服务尚未配置。请打开「管理模型」。")
		}
	default:
		for _, p := range v.Custom {
			if p.ID == c.Translate {
				c.TRURL, e = normalizeAPI(p.URL)
				if e != nil {
					return e
				}
				c.TRModel = p.Model
				c.TRToken, e = unprotectKey(p.Sealed)
				return e
			}
		}
		return errors.New("该翻译模型不存在，请重新选择。")
	}
	return nil
}

func serviceClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func verifyModel(ctx context.Context, base, model, asr, key string) error {
	if asr != "" {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		_ = w.WriteField("model", asr)
		_ = w.WriteField("language", "ja")
		_ = w.WriteField("response_format", "verbose_json")
		part, e := w.CreateFormFile("file", "setup-silence.wav")
		if e != nil {
			return errors.New("无法生成测试音频。")
		}
		_, _ = part.Write(testWAV())
		_ = w.Close()
		var reply struct {
			Text     *string         `json:"text"`
			Segments json.RawMessage `json:"segments"`
		}
		if err := modelPost(ctx, base+"/audio/transcriptions", w.FormDataContentType(), key, &buf, &reply); err != nil {
			return errors.New("识别测试未通过：" + err.Error())
		}
		if reply.Text == nil || len(reply.Segments) == 0 || reply.Segments[0] != '[' {
			return errors.New("识别服务未返回带时间戳的测试结果。")
		}
	}
	type row struct {
		ID   int    `json:"id"`
		Text string `json:"text"`
	}
	request := map[string]any{
		"model": model,
		"messages": []map[string]string{
			{"role": "system", "content": "将日语翻译为简体中文，仅返回 JSON 对象，格式为 {\"translations\":[{\"id\":1,\"text\":\"译文\"}]}。"},
			{"role": "user", "content": "[{\"id\":1,\"src\":\"おはようございます。\"}]"},
		},
	}
	request["response_format"] = map[string]string{"type": "json_object"}
	if base == groqURL && model == groqChat {
		request["reasoning_effort"] = "low"
	}
	if asr != "" {
		request["max_completion_tokens"] = 950
	} else {
		request["max_tokens"] = 950
	}
	b, _ := json.Marshal(request)
	var answer struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := modelPost(ctx, base+"/chat/completions", "application/json", key, bytes.NewReader(b), &answer); err != nil {
		return errors.New("翻译测试未通过：" + err.Error())
	}
	if len(answer.Choices) == 0 {
		return errors.New("翻译服务没有返回测试结果。")
	}
	var xmlike struct {
		Translations []row `json:"translations"`
	}
	txt := strings.TrimSpace(answer.Choices[0].Message.Content)
	if json.Unmarshal([]byte(txt), &xmlike) != nil || len(xmlike.Translations) != 1 || xmlike.Translations[0].ID != 1 || strings.TrimSpace(xmlike.Translations[0].Text) == "" {
		return errors.New("翻译服务未返回可对齐的 JSON 字幕。请更换支持 JSON 模式的模型。")
	}
	return nil
}

func testWAV() []byte {
	// One second of silence; model setup never sends the user's media or subtitles.
	const payload = 16000 * 2
	out := make([]byte, 44+payload)
	copy(out, "RIFF")
	binary.LittleEndian.PutUint32(out[4:], payload+36)
	copy(out[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(out[16:], 16)
	binary.LittleEndian.PutUint16(out[20:], 1)
	binary.LittleEndian.PutUint16(out[22:], 1)
	binary.LittleEndian.PutUint32(out[24:], 16000)
	binary.LittleEndian.PutUint32(out[28:], 32000)
	binary.LittleEndian.PutUint16(out[32:], 2)
	binary.LittleEndian.PutUint16(out[34:], 16)
	copy(out[36:], "data")
	binary.LittleEndian.PutUint32(out[40:], payload)
	return out
}

func modelPost(ctx context.Context, to, contentType, key string, body io.Reader, result any) error {
	ctx, cancel := context.WithTimeout(ctx, 24*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, to, body)
	if e != nil {
		return errors.New("API 地址无效。")
	}
	req.Header.Set("Content-Type", contentType)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, e := serviceClient(24 * time.Second).Do(req)
	if e != nil {
		return errors.New("无法连接服务，请检查地址、网络或代理。")
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 200:
		if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(result) != nil {
			return errors.New("服务未返回有效 JSON。")
		}
		return nil
	case 401, 403:
		return errors.New("API Key 无效或没有权限。")
	case 404:
		return errors.New("找不到接口或模型，请核对地址和模型 ID。")
	case 429:
		return errors.New("已达到服务额度或频率限制，稍后重试。")
	default:
		return errors.New("服务拒绝了测试请求，请核对模型是否支持所需的 API。")
	}
}
