package landing

import (
	"log/slog"
	"net/http"
	"strconv"

	"github.com/behaviorengineering/polypus/internal/gateway/assets"
)

// ServeEchartsJS serves the vendored ECharts bundle.
func ServeEchartsJS(w http.ResponseWriter, r *http.Request, log *slog.Logger) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body := assets.EchartsJS()
	w.Header().Set("Content-Type", "application/javascript")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
		return
	}
	if _, err := w.Write(body); err != nil && log != nil {
		log.Warn("landing: echarts write", "err", err)
	}
}
