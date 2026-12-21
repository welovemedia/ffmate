package middleware

import (
	"compress/gzip"
	"strings"

	"github.com/welovemedia/ffmate/v2/internal/debug"
	"goyave.dev/goyave/v5"
	"goyave.dev/goyave/v5/middleware/compress"
)

type CompressMiddleware struct {
	goyave.Component
}

func (m *CompressMiddleware) Init(_ *goyave.Server) {
	debug.Middleware.Debug("registered compress middleware")
}

func (m *CompressMiddleware) Handle(next goyave.Handler) goyave.Handler {
	// exclude /swagger/* from compression as httpSwagger drops the Content-Encoding header
	return func(response *goyave.Response, request *goyave.Request) {
		path := request.Request().URL.Path

		if strings.HasPrefix(path, "/swagger") {
			next(response, request)
			return
		}

		comress := &compress.Middleware{
			Encoders: []compress.Encoder{
				// responses are compressed on every request: the maximum levels (brotli 11, gzip 9) are meant for
				// static files compressed once and cost a multiple of the time for a few percent in size
				&compress.Brotli{Quality: 5},
				&compress.Gzip{Level: gzip.DefaultCompression},
				&compress.LZW{},
			},
		}

		compressedHandler := comress.Handle(next)
		compressedHandler(response, request)
	}
}
