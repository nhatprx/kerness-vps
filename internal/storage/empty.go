package storage

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// s3 is a client for the two requests that emptying a bucket takes. The admin API cannot do that.
type s3 struct {
	http       *http.Client
	id, secret string
}

const host = "storage"

// empty deletes all files of a bucket.
func (c s3) empty(ctx context.Context, bucket string) error {
	last := ""
	for {
		var page struct {
			Contents []struct{ Key string }
		}
		raw, err := c.send(ctx, http.MethodGet, bucket, "", "encoding-type=url&list-type=2&max-keys=1000")
		if err != nil {
			return err
		}
		if err := xml.Unmarshal(raw, &page); err != nil {
			return fmt.Errorf("Could not read the list of files: %w", err)
		}
		if len(page.Contents) == 0 {
			return nil
		}
		if page.Contents[0].Key == last {
			return errors.New("Some files could not be deleted")
		}
		last = page.Contents[0].Key
		for _, file := range page.Contents {
			key, err := url.QueryUnescape(file.Key)
			if err != nil {
				return fmt.Errorf("Could not read the list of files: %w", err)
			}
			if _, err := c.send(ctx, http.MethodDelete, bucket, key, ""); err != nil {
				return err
			}
		}
	}
}

// send signs a request without a body: https://docs.aws.amazon.com/AmazonS3/latest/API/sig-v4-header-based-auth.html
func (c s3) send(ctx context.Context, method, bucket, key, query string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, answerWithin)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://"+host, nil)
	if err != nil {
		return nil, err
	}
	path := "/" + bucket + "/" + key
	req.URL.Path, req.URL.RawPath, req.URL.RawQuery = path, escape(path), query

	at := time.Now().UTC().Format("20060102T150405Z")
	scope := at[:8] + "/" + Region + "/s3/aws4_request"
	nothing := hash("")
	request := strings.Join([]string{method, escape(path), query, "host:" + host, "x-amz-content-sha256:" + nothing, "x-amz-date:" + at, "", "host;x-amz-content-sha256;x-amz-date", nothing}, "\n")
	key4 := []byte("AWS4" + c.secret)
	for part := range strings.SplitSeq(scope, "/") {
		key4 = sign(key4, part)
	}
	signature := hex.EncodeToString(sign(key4, "AWS4-HMAC-SHA256\n"+at+"\n"+scope+"\n"+hash(request)))
	req.Header.Set("X-Amz-Date", at)
	req.Header.Set("X-Amz-Content-Sha256", nothing)
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+c.id+"/"+scope+", SignedHeaders=host;x-amz-content-sha256;x-amz-date, Signature="+signature)

	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err == nil && res.StatusCode >= 300 {
		err = garageError{res.StatusCode, res.Status}
	}
	return raw, err
}

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func sign(key []byte, s string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(s))
	return mac.Sum(nil)
}

// escape leaves alone only what the signature rules say. The functions in net/url leave more.
func escape(path string) string {
	var out strings.Builder
	for _, b := range []byte(path) {
		if 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9' || strings.IndexByte("-._~/", b) >= 0 {
			out.WriteByte(b)
		} else {
			fmt.Fprintf(&out, "%%%02X", b)
		}
	}
	return out.String()
}
