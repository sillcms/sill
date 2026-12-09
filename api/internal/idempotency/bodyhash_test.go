package idempotency

import (
	"bytes"
	"mime/multipart"
	"testing"
)

func multipartBody(t *testing.T, boundary string, fields [][2]string) ([]byte, string) {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	if err := w.SetBoundary(boundary); err != nil {
		t.Fatal(err)
	}
	for _, f := range fields {
		if err := w.WriteField(f[0], f[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes(), w.FormDataContentType()
}

func TestRequestBodyHashIgnoresPartOrder(t *testing.T) {
	a, aType := multipartBody(t, "boundary-one", [][2]string{{"alt", "A"}, {"caption", "C"}})
	b, bType := multipartBody(t, "boundary-two", [][2]string{{"caption", "C"}, {"alt", "A"}})
	if requestBodyHash(a, aType) != requestBodyHash(b, bType) {
		t.Fatal("same parts in a different order hash differently")
	}

	c, cType := multipartBody(t, "boundary-three", [][2]string{{"alt", "A"}, {"caption", "changed"}})
	if requestBodyHash(a, aType) == requestBodyHash(c, cType) {
		t.Fatal("a changed part hashes the same")
	}
}

func TestRequestBodyHashKeepsOrderWithinAName(t *testing.T) {
	a, aType := multipartBody(t, "boundary-one", [][2]string{{"tag", "x"}, {"tag", "y"}})
	b, bType := multipartBody(t, "boundary-two", [][2]string{{"tag", "y"}, {"tag", "x"}})
	if requestBodyHash(a, aType) == requestBodyHash(b, bType) {
		t.Fatal("repeated values in a different order hash the same")
	}
}
