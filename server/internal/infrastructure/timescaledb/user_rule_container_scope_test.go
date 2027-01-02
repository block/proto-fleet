package timescaledb_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/block/proto-fleet/server/internal/domain/alerts"
	"github.com/block/proto-fleet/server/internal/domain/sites/models"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/stretchr/testify/require"
)

// A CT1 is a paired device that has a site, but no building or rack. A user
// rule must reach it through its identifier or its site: the alert editor
// offers containers on that basis.
func TestUserRuleScopeReachesContainer(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	dbSvc := testutil.NewDatabaseService(t, nil)
	db, ctx := dbSvc.DB, t.Context()
	orgID := dbSvc.CreateSuperAdminUser().OrganizationID
	container, miner := dbSvc.CreateDevice(orgID, "proto"), dbSvc.CreateDevice(orgID, "proto")
	site, err := sqlstores.NewSQLSiteStore(db).CreateSite(ctx, models.CreateSiteParams{OrgID: orgID, Name: "North"})
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `
		UPDATE discovered_device SET device_class = 2
		WHERE id = (SELECT discovered_device_id FROM device WHERE id = $1)`, container.DatabaseID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, "UPDATE device SET site_id = $1 WHERE id = $2", site.ID, container.DatabaseID)
	require.NoError(t, err)
	// Both devices are offline, so only the scope decides which one fires.
	for _, device := range []string{container.ID, miner.ID} {
		_, err = db.ExecContext(ctx, `
			INSERT INTO notification_metric_sample (time, metric, organization_id, device_id, value)
			VALUES (now(), 'fleet_device_online', $1::bigint::text, $2, 0)`, orgID, device)
		require.NoError(t, err)
	}

	// Grafana only has to echo the rule, which carries the compiled SQL.
	grafana := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost:
			rule, _ := io.ReadAll(r.Body)
			_, _ = w.Write(rule)
		case r.URL.Path == "/api/v1/provisioning/alert-rules":
			_, _ = io.WriteString(w, "[]")
		default:
			_, _ = io.WriteString(w, "{}")
		}
	}))
	defer grafana.Close()
	service := alerts.NewService(alerts.NewGrafana(alerts.GrafanaConfig{URL: grafana.URL}),
		nil, nil, nil, nil, nil, nil, nil, alerts.DestinationPolicy{})

	for name, test := range map[string]struct {
		scope *alerts.RuleScope
		want  []string
	}{
		"its identifier": {&alerts.RuleScope{DeviceIDs: []string{container.ID}}, []string{container.ID}},
		"its site":       {&alerts.RuleScope{SiteIDs: []int64{site.ID}}, []string{container.ID}},
		"both kinds":     {&alerts.RuleScope{DeviceIDs: []string{container.ID, miner.ID}}, []string{container.ID, miner.ID}},
	} {
		t.Run(name, func(t *testing.T) {
			rule, err := service.CreateRule(ctx, orgID, alerts.RuleConfig{
				Name: "Offline", DurationSeconds: 1800, Offline: &alerts.OfflineRuleConfig{}, Scope: test.scope,
			}, alerts.RouteModeDefault, nil)
			require.NoError(t, err)

			rows, err := db.QueryContext(ctx, rule.CompiledSQL)
			require.NoError(t, err)
			defer rows.Close()
			var firing []string
			for rows.Next() {
				var org, device, siteID string
				var value float64
				require.NoError(t, rows.Scan(&org, &device, &siteID, &value))
				firing = append(firing, device)
			}
			require.NoError(t, rows.Err())
			require.ElementsMatch(t, test.want, firing)
		})
	}
}
