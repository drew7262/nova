// Package rokuinstall sideloads a channel zip through the Roku developer
// web installer (http://<tv>/plugin_install, HTTP digest auth).
package rokuinstall

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"regexp"
	"strings"
	"time"
)

type Installer struct {
	IP       string
	User     string
	Password string
	HTTP     *http.Client
}

func New(ip, user, password string) *Installer {
	return &Installer{IP: ip, User: user, Password: password, HTTP: &http.Client{Timeout: 90 * time.Second}}
}

// Result is what the installer page reported.
type Result struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	Status  int    `json:"status"`
}

var msgRe = regexp.MustCompile(`(?s)<font color="red">(.*?)</font>|Install Success|Identical to previous version|Received an empty zip`)

// Install uploads zip and returns the installer's message.
func (in *Installer) Install(ctx context.Context, zip []byte) (*Result, error) {
	return in.post(ctx, func(w *multipart.Writer) error {
		_ = w.WriteField("mysubmit", "Install")
		fw, err := w.CreateFormFile("archive", "channel.zip")
		if err != nil {
			return err
		}
		_, err = fw.Write(zip)
		return err
	})
}

// Delete removes the sideloaded channel.
func (in *Installer) Delete(ctx context.Context) (*Result, error) {
	return in.post(ctx, func(w *multipart.Writer) error {
		_ = w.WriteField("mysubmit", "Delete")
		fw, err := w.CreateFormFile("archive", "")
		if err != nil {
			return err
		}
		_, err = fw.Write(nil)
		return err
	})
}

// Screenshot asks the dev channel to render a screenshot and returns PNG/JPG
// bytes. Only works while the dev channel is running.
func (in *Installer) Screenshot(ctx context.Context) ([]byte, string, error) {
	res, err := in.postRaw(ctx, "/plugin_inspect", func(w *multipart.Writer) error {
		_ = w.WriteField("mysubmit", "Screenshot")
		fw, err := w.CreateFormFile("archive", "")
		if err != nil {
			return err
		}
		_, err = fw.Write(nil)
		return err
	})
	if err != nil {
		return nil, "", err
	}
	// Page references pkgs/dev.jpg?time=...
	m := regexp.MustCompile(`pkgs/dev\.(jpg|png)\?time=\d+`).FindString(string(res))
	if m == "" {
		return nil, "", fmt.Errorf("installer did not return a screenshot (is the dev channel running?)")
	}
	req, err := in.newReq(ctx, http.MethodGet, "/"+m, nil, "")
	if err != nil {
		return nil, "", err
	}
	resp, err := in.doDigest(req, nil, "")
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return b, resp.Header.Get("Content-Type"), err
}

func (in *Installer) post(ctx context.Context, fill func(*multipart.Writer) error) (*Result, error) {
	body, err := in.postRaw(ctx, "/plugin_install", fill)
	if err != nil {
		return &Result{Message: err.Error()}, err
	}
	return parsePage(string(body))
}

// parsePage extracts the installer's verdict from its HTML response.
func parsePage(txt string) (*Result, error) {
	r := &Result{Status: 200}
	// Newer firmware embeds: var params = JSON.parse('{"messages":[...]}');
	if m := regexp.MustCompile(`JSON\.parse\('(\{.*?\})'\);`).FindStringSubmatch(txt); len(m) > 1 {
		var params struct {
			Messages []struct {
				Text string `json:"text"`
				Type string `json:"type"`
			} `json:"messages"`
		}
		if json.Unmarshal([]byte(strings.ReplaceAll(m[1], `\\'`, `'`)), &params) == nil && len(params.Messages) > 0 {
			var msgs []string
			r.OK = true
			for _, msg := range params.Messages {
				if msg.Type == "error" {
					r.OK = false
				}
				msgs = append(msgs, strings.TrimSpace(msg.Text))
			}
			r.Message = strings.Join(msgs, " | ")
			if r.OK && !strings.Contains(r.Message, "Success") && !strings.Contains(r.Message, "Identical") && !strings.Contains(r.Message, "Delete") {
				r.OK = false
			}
			return r, nil
		}
	}
	switch {
	case strings.Contains(txt, "Install Success"):
		r.OK, r.Message = true, "Install Success"
	case strings.Contains(txt, "Identical to previous version"):
		r.OK, r.Message = true, "Identical to previous version (already installed)"
	case strings.Contains(txt, "Delete Succeeded"):
		r.OK, r.Message = true, "Delete Succeeded"
	default:
		if m := msgRe.FindStringSubmatch(txt); len(m) > 1 && m[1] != "" {
			r.Message = stripTags(m[1])
		} else if m := regexp.MustCompile(`(?s)<div id="status">(.*?)</div>`).FindStringSubmatch(txt); len(m) > 1 {
			r.Message = stripTags(m[1])
		} else {
			r.Message = "unexpected installer response"
		}
	}
	return r, nil
}

func stripTags(s string) string {
	s = regexp.MustCompile(`<[^>]+>`).ReplaceAllString(s, " ")
	return strings.Join(strings.Fields(s), " ")
}

func (in *Installer) postRaw(ctx context.Context, path string, fill func(*multipart.Writer) error) ([]byte, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := fill(mw); err != nil {
		return nil, err
	}
	mw.Close()
	req, err := in.newReq(ctx, http.MethodPost, path, buf.Bytes(), mw.FormDataContentType())
	if err != nil {
		return nil, err
	}
	resp, err := in.doDigest(req, buf.Bytes(), mw.FormDataContentType())
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode == 401 {
		return nil, fmt.Errorf("installer rejected the dev password (HTTP 401)")
	}
	// Roku OS 12+ answers 400 for a failed install but still renders the page
	// with the messages block, so let the caller parse it.
	if resp.StatusCode != 200 && resp.StatusCode != 400 {
		return nil, fmt.Errorf("installer HTTP %d", resp.StatusCode)
	}
	return body, nil
}

func (in *Installer) newReq(ctx context.Context, method, path string, body []byte, ctype string) (*http.Request, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+in.IP+path, rd)
	if err != nil {
		return nil, err
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	return req, nil
}

// doDigest performs the request, answering a 401 digest challenge once.
// The challenge is fetched with a bodiless request (as curl does): the TV
// answers 401 and closes the connection without reading a multipart upload,
// which otherwise surfaces as "connection forcibly closed" mid-write.
func (in *Installer) doDigest(req *http.Request, body []byte, ctype string) (*http.Response, error) {
	probe, err := in.newReq(req.Context(), req.Method, req.URL.RequestURI(), nil, ctype)
	if err != nil {
		return nil, err
	}
	resp, err := in.HTTP.Do(probe)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 401 {
		if body == nil {
			return resp, nil
		}
		// No challenge: send the real request as is.
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return in.HTTP.Do(req)
	}
	chal := resp.Header.Get("WWW-Authenticate")
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if !strings.HasPrefix(chal, "Digest ") {
		return nil, fmt.Errorf("installer wants %q auth; is Developer Mode enabled?", chal)
	}
	auth := digestHeader(chal, in.User, in.Password, req.Method, req.URL.RequestURI())
	req2, err := in.newReq(req.Context(), req.Method, req.URL.RequestURI(), body, ctype)
	if err != nil {
		return nil, err
	}
	req2.Header.Set("Authorization", auth)
	return in.HTTP.Do(req2)
}

func digestHeader(chal, user, pass, method, uri string) string {
	params := map[string]string{}
	for _, kv := range regexp.MustCompile(`(\w+)=("([^"]*)"|([^,]*))`).FindAllStringSubmatch(strings.TrimPrefix(chal, "Digest "), -1) {
		v := kv[3]
		if v == "" {
			v = kv[4]
		}
		params[kv[1]] = v
	}
	realm, nonce, qop, opaque := params["realm"], params["nonce"], params["qop"], params["opaque"]
	h := func(s string) string { sum := md5.Sum([]byte(s)); return hex.EncodeToString(sum[:]) }
	ha1 := h(user + ":" + realm + ":" + pass)
	ha2 := h(method + ":" + uri)
	cn := make([]byte, 8)
	rand.Read(cn)
	cnonce := hex.EncodeToString(cn)
	nc := "00000001"
	var response string
	if strings.Contains(qop, "auth") {
		qop = "auth"
		response = h(ha1 + ":" + nonce + ":" + nc + ":" + cnonce + ":" + qop + ":" + ha2)
	} else {
		response = h(ha1 + ":" + nonce + ":" + ha2)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `Digest username="%s", realm="%s", nonce="%s", uri="%s", response="%s"`, user, realm, nonce, uri, response)
	if qop != "" {
		fmt.Fprintf(&b, `, qop=%s, nc=%s, cnonce="%s"`, qop, nc, cnonce)
	}
	if opaque != "" {
		fmt.Fprintf(&b, `, opaque="%s"`, opaque)
	}
	if a := params["algorithm"]; a != "" {
		fmt.Fprintf(&b, `, algorithm=%s`, a)
	}
	return b.String()
}
