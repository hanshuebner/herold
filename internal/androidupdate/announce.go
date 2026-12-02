package androidupdate

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/hanshuebner/herold/internal/fcm"
	"github.com/hanshuebner/herold/internal/store"
)

// announcePage is the principal page size used while walking subscriptions.
const announcePage = 256

// pushPayload is the data.payload the Android client reads; the client
// answers kind "app-update" by running its update check.
type pushPayload struct {
	Kind        string `json:"kind"`
	VersionName string `json:"versionName"`
	VersionCode int    `json:"versionCode"`
}

// FCMAnnouncer sends an FCM data-only message to every verified FCM push
// subscription when a release is announced.
type FCMAnnouncer struct {
	Store  store.Store
	Sender *fcm.Sender
	Logger *slog.Logger
}

// Announce implements Announcer.
func (a *FCMAnnouncer) Announce(ctx context.Context, rel Release) error {
	logger := a.Logger
	if logger == nil {
		logger = slog.Default()
	}
	raw, err := json.Marshal(pushPayload{Kind: "app-update", VersionName: rel.VersionName, VersionCode: rel.VersionCode})
	if err != nil {
		return err
	}
	var after store.PrincipalID
	sent := 0
	for {
		principals, err := a.Store.Meta().ListPrincipals(ctx, after, announcePage)
		if err != nil {
			return fmt.Errorf("androidupdate: list principals: %w", err)
		}
		for _, pr := range principals {
			after = pr.ID
			subs, err := a.Store.Meta().ListPushSubscriptionsByPrincipal(ctx, pr.ID)
			if err != nil {
				return fmt.Errorf("androidupdate: list push subscriptions: %w", err)
			}
			for _, sub := range subs {
				if sub.Transport.Normalized() != store.PushTransportFCM || sub.FCMToken == "" || !sub.Verified {
					continue
				}
				status, body, err := a.Sender.Send(ctx, fcm.Message{
					Token:           sub.FCMToken,
					Data:            map[string]string{"payload": string(raw)},
					AndroidPriority: fcm.PriorityNormal,
				})
				switch {
				case err != nil:
					logger.Warn("androidupdate: fcm send", slog.Uint64("subscription", uint64(sub.ID)),
						slog.String("err", err.Error()))
				case status == http.StatusNotFound:
					_ = a.Store.Meta().DeletePushSubscription(ctx, sub.ID)
				case status >= 200 && status < 300:
					sent++
				default:
					logger.Warn("androidupdate: fcm unexpected status", slog.Uint64("subscription", uint64(sub.ID)),
						slog.Int("status", status), slog.String("body", string(body)))
				}
			}
		}
		if len(principals) < announcePage {
			break
		}
	}
	logger.Info("androidupdate: announced release", slog.String("version", rel.VersionName), slog.Int("sent", sent))
	return nil
}
