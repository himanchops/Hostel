package handlers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/winnow/hostel/internal/storage"
)

// maxUploadSize is the largest file accepted (MAX_UPLOAD_BYTES, lib/pickFile.ts).
const maxUploadSize = 10 << 20 // 10 MB

// uploadEnvelope is room for the form around the file, so a file of exactly
// the limit still fits.
const uploadEnvelope = 64 << 10

var allowedMIME = map[string]string{
	"image/jpeg":      ".jpg",
	"image/png":       ".png",
	"image/webp":      ".webp",
	"application/pdf": ".pdf",
}

type UploadHandler struct {
	storage storage.Service
}

func NewUploadHandler(s storage.Service) *UploadHandler {
	return &UploadHandler{storage: s}
}

// PublicUpload handles file uploads that require no authentication (e.g. tenant registration).
func (h *UploadHandler) PublicUpload(c echo.Context) error {
	return h.handle(c, "public")
}

// TenantUpload handles file uploads authenticated by tenant JWT (e.g. payment proofs).
func (h *UploadHandler) TenantUpload(c echo.Context) error {
	return h.handle(c, "tenant")
}

func (h *UploadHandler) handle(c echo.Context, prefix string) error {
	c.Request().Body = http.MaxBytesReader(c.Response().Writer, c.Request().Body, maxUploadSize+uploadEnvelope)

	file, err := c.FormFile("file")
	// Past the limit the body stops being read, so a file that is too large
	// arrives here as an error, not as a file with a size.
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) || (err == nil && file.Size > maxUploadSize) {
		return c.JSON(http.StatusBadRequest, errorResponse("That file is too large. The limit is 10 MB."))
	}
	if err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse("Choose a file to upload."))
	}

	// Validate MIME type
	ct := file.Header.Get("Content-Type")
	// Strip parameters (e.g. "image/jpeg; charset=utf-8")
	ct = strings.Split(ct, ";")[0]
	ct = strings.TrimSpace(ct)
	ext, ok := allowedMIME[ct]
	if !ok {
		return c.JSON(http.StatusBadRequest, errorResponse("That file type isn't accepted. Use a photo (JPEG, PNG or WebP) or a PDF."))
	}

	src, err := file.Open()
	if err != nil {
		return serverError(c, err, "failed to read file")
	}
	defer src.Close()

	key := fmt.Sprintf("%s/%s%s", prefix, randomHex(16), ext)
	if err := h.storage.Upload(context.Background(), key, ct, src); err != nil {
		return serverError(c, err, "failed to store file")
	}

	// The key, not a link: the client sends it back in the registration or
	// payment and never opens it. Reads mint their own expiring links.
	return c.JSON(http.StatusOK, map[string]string{"key": key})
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}
