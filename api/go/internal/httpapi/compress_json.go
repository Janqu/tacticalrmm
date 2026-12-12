package httpapi

import (
	"bytes"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"
)

// compressJSON gzips buffered JSON responses: nginx does not compress
// proxied responses by default (gzip_proxied off, gzip_types text/html), so
// the agent list and other large reads went out uncompressed. Streams (SSE,
// downloads) and small or already encoded bodies are left alone.
func compressJSON(c fiber.Ctx) error {
	if err := c.Next(); err != nil {
		return err
	}
	res := c.Response()
	if res.IsBodyStream() || len(res.Body()) < 1024 || len(res.Header.Peek(fiber.HeaderContentEncoding)) > 0 ||
		!bytes.HasPrefix(res.Header.ContentType(), []byte(fiber.MIMEApplicationJSON)) {
		return nil
	}
	res.Header.Add(fiber.HeaderVary, fiber.HeaderAcceptEncoding)
	if !strings.Contains(c.Get(fiber.HeaderAcceptEncoding), "gzip") {
		return nil
	}
	res.SetBodyRaw(fasthttp.AppendGzipBytesLevel(nil, res.Body(), fasthttp.CompressDefaultCompression))
	res.Header.Set(fiber.HeaderContentEncoding, "gzip")
	return nil
}
