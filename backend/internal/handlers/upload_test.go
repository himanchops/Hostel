package handlers

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
)

// A file over the limit once said "Choose a file to upload.", because the
// body is cut off before there is a file to measure (Dec 2026).
func TestUploadSize(t *testing.T) {
	upload := func(field string, size int) *httptest.ResponseRecorder {
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		part, err := w.CreatePart(textproto.MIMEHeader{
			"Content-Disposition": {`form-data; name="` + field + `"; filename="id.pdf"`},
			"Content-Type":        {"application/pdf"},
		})
		if err != nil {
			t.Fatal(err)
		}
		part.Write(make([]byte, size))
		w.Close()

		req := httptest.NewRequest(http.MethodPost, "/public/upload", &body)
		req.Header.Set("Content-Type", w.FormDataContentType())
		rec := httptest.NewRecorder()
		if err := NewUploadHandler(&fakeStorage{}).PublicUpload(echo.New().NewContext(req, rec)); err != nil {
			t.Fatal(err)
		}
		return rec
	}

	const tooLarge = "That file is too large. The limit is 10 MB."
	for _, tc := range []struct {
		name  string
		field string
		size  int
		code  int
		says  string
	}{
		{"exactly the limit", "file", maxUploadSize, 200, `"key":"public/`},
		{"one byte over", "file", maxUploadSize + 1, 400, tooLarge},
		{"far over", "file", 3 * maxUploadSize, 400, tooLarge},
		{"no file at all", "other", 10, 400, "Choose a file to upload."},
	} {
		rec := upload(tc.field, tc.size)
		if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.says) {
			t.Errorf("%s: got %d %s, want %d %q", tc.name, rec.Code, rec.Body, tc.code, tc.says)
		}
	}
}
