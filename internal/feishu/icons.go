package feishu

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"time"
)

//go:embed icons/*.png
var icons embed.FS

type iconStore interface {
	GetKV(string) (string, bool, error)
	SetKV(string, string) error
}

func (c *Client) SyncIcons(ctx context.Context, st iconStore) {
	if c.dryRun {
		return
	}
	for ctx.Err() == nil {
		err := c.syncIcons(ctx, st)
		if err == nil {
			c.logger.Info("三个应用图标已就绪")
			return
		}
		c.logger.Warn("应用图标暂不可用，保留文字显示，5 分钟后重试", "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Minute):
		}
	}
}
func (c *Client) syncIcons(ctx context.Context, st iconStore) error {
	for _, p := range []string{"codex", "antigravity", "claude"} {
		data, err := icons.ReadFile("icons/" + p + ".png")
		if err != nil {
			return err
		}
		k := fmt.Sprintf("icon:%s:%s:%x", c.appID, p, sha256.Sum256(data))
		key, ok, err := st.GetKV(k)
		if err != nil {
			return err
		}
		if !ok || key == "" {
			key, err = c.uploadIcon(ctx, p, data)
			if err != nil {
				return err
			}
			if err = st.SetKV(k, key); err != nil {
				return err
			}
		}
		c.iconKeys.Store(p, key)
	}
	return nil
}
func (c *Client) IconKey(p string) string {
	v, _ := c.iconKeys.Load(p)
	key, _ := v.(string)
	return key
}
func (c *Client) uploadIcon(ctx context.Context, p string, data []byte) (string, error) {
	token, err := c.getToken(ctx)
	if err != nil {
		return "", err
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	if err = w.WriteField("image_type", "message"); err != nil {
		return "", err
	}
	f, err := w.CreateFormFile("image", p+".png")
	if err != nil {
		return "", err
	}
	if _, err = f.Write(data); err != nil {
		return "", err
	}
	if err = w.Close(); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", feishuOpenBase+"/im/v1/images", &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		Code int
		Data struct {
			Key string `json:"image_key"`
		}
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", err
	}
	if out.Code != 0 || out.Data.Key == "" {
		if out.Code == 99991672 {
			c.invalidateToken()
		}
		return "", fmt.Errorf("upload %s HTTP %d code=%d", p, resp.StatusCode, out.Code)
	}
	return out.Data.Key, nil
}
func (c *Card) ProductLine(text, key string) {
	el := CardElement{Tag: "markdown", Content: text}
	if key != "" {
		el.Icon = &CardHeaderIcon{Tag: "custom_icon", ImgKey: key}
	}
	c.Body.Elements = append(c.Body.Elements, el)
}
