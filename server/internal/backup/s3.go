package backup

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"
)

// S3 (o compatible) con la firma SigV4, sin el SDK de Amazon.
type s3Dest struct {
	c    Config
	http *http.Client
	now  func() time.Time
}

func newS3(c Config) *s3Dest {
	return &s3Dest{c: c, http: &http.Client{Timeout: 10 * time.Minute}, now: time.Now}
}

func (d *s3Dest) key(name string) string {
	p := strings.Trim(d.c.Prefix, "/")
	if p == "" {
		return name
	}
	return p + "/" + name
}

// uriEncode codifica como pide SigV4 (RFC 3986; la barra se deja en las rutas).
func uriEncode(s string, keepSlash bool) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		case c == '/' && keepSlash:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func hmacSHA256(key []byte, s string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(s))
	return m.Sum(nil)
}

// request arma y firma un pedido a S3. objKey "" = el bucket.
func (d *s3Dest) request(ctx context.Context, method, objKey string, query url.Values, body []byte) (*http.Response, error) {
	ep, err := url.Parse(strings.TrimSuffix(d.c.Endpoint, "/"))
	if err != nil {
		return nil, err
	}
	host := ep.Host
	p := "/" + uriEncode(objKey, true)
	if d.c.PathStyle {
		p = "/" + uriEncode(d.c.Bucket, false) + p
	} else {
		host = d.c.Bucket + "." + host
	}
	if objKey == "" && d.c.PathStyle {
		p = "/" + uriEncode(d.c.Bucket, false) + "/"
	}
	// Consulta canónica: claves y valores codificados, ordenados.
	keys := make([]string, 0, len(query))
	for k := range query {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var qs []string
	for _, k := range keys {
		qs = append(qs, uriEncode(k, false)+"="+uriEncode(query.Get(k), false))
	}
	rawQuery := strings.Join(qs, "&")

	sum := sha256.Sum256(body)
	payloadHash := hex.EncodeToString(sum[:])
	t := d.now().UTC()
	amzDate := t.Format("20060102T150405Z")
	day := t.Format("20060102")
	canonical := strings.Join([]string{method, p, rawQuery,
		"host:" + host + "\nx-amz-content-sha256:" + payloadHash + "\nx-amz-date:" + amzDate + "\n",
		"host;x-amz-content-sha256;x-amz-date", payloadHash}, "\n")
	ch := sha256.Sum256([]byte(canonical))
	scope := day + "/" + d.c.Region + "/s3/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(ch[:])
	k := hmacSHA256([]byte("AWS4"+d.c.SecretKey), day)
	k = hmacSHA256(k, d.c.Region)
	k = hmacSHA256(k, "s3")
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, toSign))

	u := ep.Scheme + "://" + host + p
	if rawQuery != "" {
		u += "?" + rawQuery
	}
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Host = host
	req.ContentLength = int64(len(body))
	req.Header.Set("x-amz-content-sha256", payloadHash)
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+d.c.AccessKey+"/"+scope+
		", SignedHeaders=host;x-amz-content-sha256;x-amz-date, Signature="+sig)
	return d.http.Do(req)
}

// s3Error resume una respuesta de error de S3 (el código, sin repetir datos del pedido).
func s3Error(r *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
	var e struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	_ = xml.Unmarshal(b, &e)
	if e.Code != "" {
		return fmt.Errorf("S3 %d: %s (%s)", r.StatusCode, e.Code, e.Message)
	}
	return fmt.Errorf("S3 %d", r.StatusCode)
}

func (d *s3Dest) Put(ctx context.Context, name string, data []byte) error {
	r, err := d.request(ctx, http.MethodPut, d.key(name), nil, data)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode/100 != 2 {
		return s3Error(r)
	}
	return nil
}

func (d *s3Dest) List(ctx context.Context) ([]Entry, error) {
	var out []Entry
	token := ""
	for page := 0; page < 100; page++ {
		q := url.Values{"list-type": {"2"}}
		if p := strings.Trim(d.c.Prefix, "/"); p != "" {
			q.Set("prefix", p+"/")
		}
		if token != "" {
			q.Set("continuation-token", token)
		}
		r, err := d.request(ctx, http.MethodGet, "", q, nil)
		if err != nil {
			return nil, err
		}
		if r.StatusCode/100 != 2 {
			err := s3Error(r)
			r.Body.Close()
			return nil, err
		}
		var res struct {
			Contents []struct {
				Key          string    `xml:"Key"`
				Size         int64     `xml:"Size"`
				LastModified time.Time `xml:"LastModified"`
			} `xml:"Contents"`
			IsTruncated           bool   `xml:"IsTruncated"`
			NextContinuationToken string `xml:"NextContinuationToken"`
		}
		err = xml.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&res)
		r.Body.Close()
		if err != nil {
			return nil, err
		}
		for _, c := range res.Contents {
			name := c.Key[strings.LastIndex(c.Key, "/")+1:]
			if ValidName(name) && c.Key == d.key(name) {
				out = append(out, Entry{Name: name, Size: c.Size, Time: c.LastModified})
			}
		}
		if !res.IsTruncated || res.NextContinuationToken == "" {
			break
		}
		token = res.NextContinuationToken
	}
	return sortEntries(out), nil
}

func (d *s3Dest) Get(ctx context.Context, name string) ([]byte, error) {
	if !ValidName(name) {
		return nil, os.ErrNotExist
	}
	r, err := d.request(ctx, http.MethodGet, d.key(name), nil, nil)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	if r.StatusCode == http.StatusNotFound {
		return nil, os.ErrNotExist
	}
	if r.StatusCode/100 != 2 {
		return nil, s3Error(r)
	}
	return io.ReadAll(io.LimitReader(r.Body, maxFile))
}

func (d *s3Dest) Delete(ctx context.Context, name string) error {
	if !ValidName(name) {
		return os.ErrNotExist
	}
	r, err := d.request(ctx, http.MethodDelete, d.key(name), nil, nil)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode/100 != 2 {
		return s3Error(r)
	}
	return nil
}

func (d *s3Dest) Close() error { return nil }
