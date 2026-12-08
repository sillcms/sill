package deploy

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"time"
)

// SignHook adds the X-CMS-Signature, X-CMS-Timestamp and
// X-CMS-Timestamp-Signature headers that receivers of CMS hooks verify.
func SignHook(req *http.Request, secret string, body []byte, now time.Time) {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	req.Header.Set("X-CMS-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	// The body-only signature can be replayed forever; receivers that check
	// this one can reject requests whose timestamp is too old.
	timestamp := strconv.FormatInt(now.Unix(), 10)
	mac = hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	req.Header.Set("X-CMS-Timestamp", timestamp)
	req.Header.Set("X-CMS-Timestamp-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
}
