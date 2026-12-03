package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NYTimes/gziphandler"
	"github.com/spf13/cobra"

	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/logging"
)

var (
	imageProxyPort        string
	imageProxyURL         string
	imageProxyClear       bool
	imageProxyExternalURL string
	imageProxySkipConfig  bool
)

// Steps reported as failed_step when image-proxy stops before or while serving.
const (
	imageProxyStepFindProject  = "find_project"
	imageProxyStepReadConfig   = "read_config"
	imageProxyStepUpstreamURL  = "upstream_url"
	imageProxyStepPublicFolder = "public_folder"
	imageProxyStepCacheDir     = "cache_dir"
	imageProxyStepWriteConfig  = "write_config"
	imageProxyStepListen       = "listen"
)

// resolveImageProxySetup reads the project config and returns the upstream URL and the public folder to serve.
func resolveImageProxySetup(ctx context.Context, projectRoot, configPath, flagURL string) (string, *url.URL, string, error) {
	cfg, err := shop.ReadConfig(ctx, shop.SearchConfigPath(ctx, projectRoot, configPath), configPath == "")
	if err != nil {
		return "", nil, "", tracking.FailedAt(imageProxyStepReadConfig, err)
	}

	upstreamURL := flagURL
	if upstreamURL == "" && cfg.ImageProxy != nil && cfg.ImageProxy.URL != "" {
		upstreamURL = cfg.ImageProxy.URL
	}

	if upstreamURL == "" {
		return "", nil, "", tracking.FailedAt(imageProxyStepUpstreamURL, errors.New("upstream URL must be provided either via --url flag or in "+cfg.GetStorageLocation()))
	}

	upstream, err := url.Parse(upstreamURL)
	if err != nil {
		return "", nil, "", tracking.FailedAt(imageProxyStepUpstreamURL, fmt.Errorf("invalid upstream URL: %w", err))
	}

	publicPath := filepath.Join(projectRoot, "public")
	stat, err := os.Stat(publicPath)
	if err != nil || !stat.IsDir() {
		return "", nil, "", tracking.FailedAt(imageProxyStepPublicFolder, fmt.Errorf("public folder not found at %s", publicPath))
	}

	return upstreamURL, upstream, publicPath, nil
}

// newImageReverseProxy creates a reverse proxy for the image proxy upstream.
func newImageReverseProxy(upstream *url.URL) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(req *httputil.ProxyRequest) {
			req.SetURL(upstream)
			req.Out.URL.RawQuery = joinRawQuery(upstream.RawQuery, req.In.URL.RawQuery)
			req.SetXForwarded()

			// Strip Accept-Encoding from the outgoing request so Go's Transport
			// transparently decompresses upstream responses. This ensures the
			// cache always stores identity-encoded (uncompressed) content, avoiding
			// double-compression when serving cache hits through the gzip handler.
			req.Out.Header.Del("Accept-Encoding")
		},
	}
}

func joinRawQuery(targetQuery, requestQuery string) string {
	if targetQuery == "" || requestQuery == "" {
		return targetQuery + requestQuery
	}

	return targetQuery + "&" + requestQuery
}

// cacheReadCloser wraps a response body, teeing reads into a buffer.
// When the body is closed, onClose is called to persist the captured bytes.
type cacheReadCloser struct {
	io.ReadCloser
	tee     io.Reader
	onClose func()
}

func (c *cacheReadCloser) Read(p []byte) (int, error) {
	return c.tee.Read(p)
}

func (c *cacheReadCloser) Close() error {
	err := c.ReadCloser.Close()
	c.onClose()
	return err
}

var projectImageProxyCmd = &cobra.Command{
	Use:   "image-proxy",
	Short: "Start a proxy server for serving images from the public folder",
	Long: `Start an HTTP server that serves files from the public folder of the closest Shopware project.
If a file is not found locally, it proxies the request to the upstream server.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		path, err := shop.FindClosestShopwareProject(false)
		if err != nil {
			return tracking.FailedAt(imageProxyStepFindProject, err)
		}

		upstreamURL, upstream, publicPath, err := resolveImageProxySetup(cmd.Context(), path, projectConfigPath, imageProxyURL)
		if err != nil {
			return err
		}

		// Create cache directory
		cacheDir := filepath.Join(path, "var", "cache", "image-proxy")

		// Clear cache if requested
		if imageProxyClear {
			logging.FromContext(cmd.Context()).Infof("Clearing cache directory: %s", cacheDir)
			_ = os.RemoveAll(cacheDir)
		}

		// Ensure cache directory exists
		if err := os.MkdirAll(cacheDir, 0755); err != nil {
			return tracking.FailedAt(imageProxyStepCacheDir, fmt.Errorf("failed to create cache directory: %w", err))
		}

		// Create reverse proxy that captures response bodies for caching
		proxy := newImageReverseProxy(upstream)
		proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
			logging.FromContext(cmd.Context()).Errorf("Proxy error: %v", err)
			http.Error(w, "Bad Gateway", http.StatusBadGateway)
		}

		// ModifyResponse tees the response body so that bytes are captured for
		// caching as the reverse proxy streams them to the client. This avoids
		// buffering the entire response in memory before writing.
		proxy.ModifyResponse = func(res *http.Response) error {
			if res.StatusCode != http.StatusOK {
				return nil
			}

			cleanPath := filepath.Clean(res.Request.URL.Path)
			contentType := res.Header.Get("Content-Type")
			cachePath := filepath.Join(cacheDir, strings.ReplaceAll(cleanPath, "/", "_"))
			cacheMetaPath := cachePath + ".meta"

			var buf bytes.Buffer
			res.Body = &cacheReadCloser{
				ReadCloser: res.Body,
				tee:        io.TeeReader(res.Body, &buf),
				onClose: func() {
					if buf.Len() == 0 {
						return
					}

					if dir := filepath.Dir(cachePath); dir != cacheDir {
						_ = os.MkdirAll(dir, 0755)
					}

					if err := os.WriteFile(cachePath, buf.Bytes(), 0644); err == nil {
						if contentType != "" {
							_ = os.WriteFile(cacheMetaPath, []byte(contentType), 0644)
						}
						logging.FromContext(cmd.Context()).Debugf("Cached file: %s", cleanPath)
					}
				},
			}

			return nil
		}

		// Create handler
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Clean the path
			cleanPath := filepath.Clean(r.URL.Path)
			if cleanPath == "/" {
				cleanPath = "/index.html"
			}

			// Try to serve from local public folder
			localPath := filepath.Join(publicPath, cleanPath)

			// Security check: ensure the path is within public folder
			if !strings.HasPrefix(localPath, publicPath) {
				http.Error(w, "Invalid path", http.StatusBadRequest)
				return
			}

			// Check if file exists locally
			if info, err := os.Stat(localPath); err == nil && !info.IsDir() {
				logging.FromContext(cmd.Context()).Debugf("Serving local file: %s", cleanPath)
				http.ServeFile(w, r, localPath)
				return
			}

			// Check cache
			cachePath := filepath.Join(cacheDir, strings.ReplaceAll(cleanPath, "/", "_"))
			cacheMetaPath := cachePath + ".meta"
			if data, err := os.ReadFile(cachePath); err == nil {
				logging.FromContext(cmd.Context()).Debugf("Serving from cache: %s", cleanPath)

				// Read content type from meta file if it exists
				if metaData, err := os.ReadFile(cacheMetaPath); err == nil {
					w.Header().Set("Content-Type", string(metaData))
				}

				w.Header().Set("X-Cache", "HIT")
				_, _ = w.Write(data)
				return
			}

			// If not found locally or in cache, proxy to upstream
			logging.FromContext(cmd.Context()).Debugf("Proxying to upstream: %s", cleanPath)

			proxy.ServeHTTP(w, r)
		})

		// Prepare server address
		addr := ":" + imageProxyPort

		// Setup config file management if not skipped
		var cleanup func()
		if !imageProxySkipConfig {
			// Create Shopware config file
			configDir := filepath.Join(path, "config", "packages")
			configFile := filepath.Join(configDir, "zzz-sw-cli-image-proxy.yml")

			// Ensure config directory exists
			if err := os.MkdirAll(configDir, 0755); err != nil {
				return tracking.FailedAt(imageProxyStepWriteConfig, fmt.Errorf("failed to create config directory: %w", err))
			}

			// Determine the URL to use in Shopware config
			configURL := "http://localhost:" + imageProxyPort
			if imageProxyExternalURL != "" {
				configURL = strings.TrimSuffix(imageProxyExternalURL, "/")
			}

			// Write Shopware configuration
			configContent := fmt.Sprintf(`shopware:
  filesystem:
    public:
      type: "local"
      url: '%s'
      config:
        root: "%%kernel.project_dir%%/public"
`, configURL)

			if err := os.WriteFile(configFile, []byte(configContent), 0644); err != nil {
				return tracking.FailedAt(imageProxyStepWriteConfig, fmt.Errorf("failed to write Shopware config: %w", err))
			}

			logging.FromContext(cmd.Context()).Infof("Created Shopware config: %s (URL: %s)", configFile, configURL)

			// Setup cleanup handler (runs on context cancellation and normal return)
			cleanup = func() {
				if err := os.Remove(configFile); err != nil && !os.IsNotExist(err) {
					logging.FromContext(cmd.Context()).Errorf("Failed to remove config file: %v", err)
				} else {
					logging.FromContext(cmd.Context()).Infof("Removed Shopware config: %s", configFile)
				}
			}
			defer cleanup()
		} else {
			logging.FromContext(cmd.Context()).Infof("Skipping Shopware config file creation")
		}

		// Start server
		logging.FromContext(cmd.Context()).Infof("Starting image proxy server on %s", addr)
		logging.FromContext(cmd.Context()).Infof("Serving files from: %s", publicPath)
		logging.FromContext(cmd.Context()).Infof("Proxying to: %s", upstreamURL)
		logging.FromContext(cmd.Context()).Infof("Cache directory: %s", cacheDir)

		// Enable gzip compression for text-based content types.
		// Binary image formats (JPEG, PNG, GIF, WebP) are excluded because
		// they are already compressed and gzip provides no benefit.
		gzipWrapper, _ := gziphandler.GzipHandlerWithOpts(
			gziphandler.MinSize(gziphandler.DefaultMinSize),
			gziphandler.ContentTypes([]string{
				"text/html",
				"text/css",
				"text/javascript",
				"application/javascript",
				"application/json",
				"application/vnd.api+json",
				"image/svg+xml",
				"text/xml",
				"application/xml",
				"text/plain",
			}),
		)

		server := &http.Server{
			Addr:              addr,
			Handler:           gzipWrapper(handler),
			ReadHeaderTimeout: time.Second,
		}

		// ListenAndServe blocks and does not observe context cancellation from
		// signal.NotifyContext in root. Run it in a goroutine so Ctrl+C, SIGTERM
		// or a hangup can shut the server down and run deferred cleanup.
		errCh := make(chan error, 1)
		go func() {
			errCh <- server.ListenAndServe()
		}()

		select {
		case err := <-errCh:
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				return tracking.FailedAt(imageProxyStepListen, err)
			}
		case <-cmd.Context().Done():
			logging.FromContext(cmd.Context()).Infof("Shutting down image proxy...")

			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := server.Shutdown(shutdownCtx); err != nil {
				logging.FromContext(cmd.Context()).Errorf("Server shutdown: %v", err)
				_ = server.Close()
			}
			cancel()

			// Drain ListenAndServe result (http.ErrServerClosed is expected).
			if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
				return err
			}
		}

		return nil
	},
}

func init() {
	projectRootCmd.AddCommand(projectImageProxyCmd)
	projectImageProxyCmd.Flags().StringVar(&imageProxyPort, "port", "8080", "Port for the image proxy server to listen on")
	projectImageProxyCmd.Flags().StringVar(&imageProxyURL, "url", "", "Upstream server URL (overrides project config)")
	projectImageProxyCmd.Flags().BoolVar(&imageProxyClear, "clear", false, "Clear the image proxy cache before starting the server")
	projectImageProxyCmd.Flags().StringVar(&imageProxyExternalURL, "external-url", "", "Public image proxy URL for Shopware config (e.g. for a reverse proxy setup)")
	projectImageProxyCmd.Flags().BoolVar(&imageProxySkipConfig, "skip-config", false, "Skip creating the Shopware image-proxy config file")
}
