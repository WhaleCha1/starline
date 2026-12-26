package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
)

var errEventLimitReached = errors.New("event limit reached")

func newHealthCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "health",
		Short: "查询守护进程健康探活（/api/health）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/health", nil, nil, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				uptime, _ := apiclient.AsFloat(res, "uptime_s")
				fmt.Fprintf(opts.out, "ok=%v version=%s mihomo_connected=%v samples=%d uptime=%.0fs\n",
					apiclient.AsBool(res, "ok"),
					apiclient.AsString(res, "version"),
					apiclient.AsBool(res, "mihomo_connected"),
					apiclient.AsInt(res, "sample_count"),
					uptime,
				)
				return nil
			})
		},
	}
}

func newEventsCmd(opts *cliOptions) *cobra.Command {
	var (
		typesRaw string
		sinceID  uint64
		limit    int
	)
	cmd := &cobra.Command{
		Use:   "events",
		Short: "实时订阅控制面领域事件流（GET /api/events SSE）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 0 {
				return apiclient.ValidateArgsErr("--limit must be >= 0")
			}
			q := url.Values{}
			if t := strings.TrimSpace(typesRaw); t != "" {
				q.Set("types", t)
			}
			if sinceID > 0 {
				q.Set("since_id", strconv.FormatUint(sinceID, 10))
			}

			c, err := opts.client()
			if err != nil {
				return err
			}

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			seen := 0
			err = c.StreamSSEEvents(ctx, "/api/events", q, func(ev apiclient.SSEEvent) error {
				if ev.Event == "dropped" {
					if opts.jsonOut {
						return writeDroppedNDJSON(opts, ev)
					}
					fmt.Fprintf(opts.err, "warning: events dropped (%s)\n", compactJSONString(ev.Data))
					return nil
				}

				if opts.jsonOut {
					fmt.Fprintf(opts.out, "%s\n", compactJSONString(ev.Data))
				} else {
					printEventLine(opts, ev)
				}

				seen++
				if limit > 0 && seen >= limit {
					return errEventLimitReached
				}
				return nil
			})
			if errors.Is(err, errEventLimitReached) {
				return nil
			}
			return err
		},
	}
	cmd.Flags().StringVar(&typesRaw, "types", "", "comma-separated event type filter (e.g. routing_mode,kernel_state; also sysproxy_state,service_state,profile_changed,config_reloaded,proxy_switched,recovery,probe_finished,health,snapshot)")
	cmd.Flags().Uint64Var(&sinceID, "since-id", 0, "replay events after this event ID")
	cmd.Flags().IntVar(&limit, "limit", 0, "stop after receiving N events (0 = stream until Ctrl+C)")
	return cmd
}

func compactJSONString(data []byte) string {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return "{}"
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, trimmed); err != nil {
		return strings.ReplaceAll(string(trimmed), "\n", " ")
	}
	return buf.String()
}

func writeDroppedNDJSON(opts *cliOptions, ev apiclient.SSEEvent) error {
	obj := map[string]any{
		"type": "dropped",
	}
	if ev.ID != "" {
		obj["id"] = ev.ID
	}
	if len(bytes.TrimSpace(ev.Data)) > 0 {
		var parsed any
		if err := json.Unmarshal(ev.Data, &parsed); err == nil {
			obj["data"] = parsed
		} else {
			obj["data"] = string(ev.Data)
		}
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	fmt.Fprintf(opts.out, "%s\n", raw)
	return nil
}

func printEventLine(opts *cliOptions, ev apiclient.SSEEvent) {
	var parsed map[string]any
	if err := json.Unmarshal(ev.Data, &parsed); err != nil {
		id := ev.ID
		if id == "" {
			id = "-"
		}
		evType := ev.Event
		if evType == "" {
			evType = "message"
		}
		fmt.Fprintf(opts.out, "#%s %s %s\n", id, evType, compactJSONString(ev.Data))
		return
	}

	id := ev.ID
	if id == "" {
		id = apiclient.AsString(parsed, "id")
	}
	if id == "" {
		id = "-"
	}
	evType := ev.Event
	if evType == "" {
		evType = apiclient.AsString(parsed, "type")
	}
	if evType == "" {
		evType = "message"
	}
	ts := apiclient.ShortTS(apiclient.AsString(parsed, "ts"))
	dataStr := "{}"
	if dataVal, ok := parsed["data"]; ok && dataVal != nil {
		if b, err := json.Marshal(dataVal); err == nil {
			dataStr = string(b)
		}
	} else {
		dataStr = compactJSONString(ev.Data)
	}

	if ts != "" {
		fmt.Fprintf(opts.out, "#%s %s %s %s\n", id, ts, evType, dataStr)
		return
	}
	fmt.Fprintf(opts.out, "#%s %s %s\n", id, evType, dataStr)
}
