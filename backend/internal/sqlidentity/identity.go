package sqlidentity

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"time"
)

func Sign(out *http.Request, id, tenant, key string) {
	claims, _ := json.Marshal(map[string]any{
		"id": id, "tenant": tenant, "method": out.Method,
		"target": out.URL.RequestURI(), "aud": "spark-console-sql", "exp": time.Now().Add(45 * time.Second).Unix(),
	})
	payload := base64.RawURLEncoding.EncodeToString(claims)
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(payload))
	out.Header.Set("X-Spark-SQL-Identity", payload+"."+base64.RawURLEncoding.EncodeToString(mac.Sum(nil)))
}
