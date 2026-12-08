package foremanimport

import (
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/block/proto-fleet/server/internal/domain/fleetimport"
	"github.com/block/proto-fleet/server/internal/infrastructure/foreman"
)

// parseModel extracts the model from a Foreman type name by stripping
// the first word (manufacturer prefix) and any firmware suffix in parentheses.
// Example: "Antminer S21 Pro (vnish)" → "S21 Pro"
func parseModel(typeName string) string {
	parts := strings.Fields(typeName)
	if len(parts) <= 1 {
		return typeName
	}

	// Drop the first word (manufacturer prefix)
	rest := strings.Join(parts[1:], " ")

	// Strip parenthesized firmware suffix: "(vnish)", "(200T)", etc.
	if idx := strings.LastIndex(rest, "("); idx > 0 {
		rest = strings.TrimSpace(rest[:idx])
	}

	if rest == "" {
		return typeName
	}
	return rest
}

// normalizeForemanData normalizes equipment metadata only. Foreman cannot supply
// complete pool credentials, so observed pools never become Fleet configurations.
// Existing miner settings and Fleet configuration assignments remain untouched.
func normalizeForemanData(
	miners []foreman.Miner,
	groups []foreman.SiteMapGroup,
	racks []foreman.SiteMapRack,
) *fleetimport.ImportData {
	groupByID := make(map[int]foreman.SiteMapGroup)
	for _, g := range groups {
		groupByID[g.ID] = g
	}

	importMiners := make([]fleetimport.ImportMiner, 0, len(miners))

	for _, m := range miners {
		// Leave WorkerName unset: Foreman reports full pool usernames, not explicit Fleet worker names.
		im := fleetimport.ImportMiner{
			SourceID: fmt.Sprintf("%d", m.ID),
			IP:       m.IP,
			MAC:      m.MAC,
			Name:     m.Name,
			Model:    parseModel(m.Type.Name),
		}
		if m.Location != nil {
			im.RackID = fmt.Sprintf("%d", m.Location.RackID)
			im.Row = int32(m.Location.Row)      //nolint:gosec // Foreman rack positions are small integers
			im.Column = int32(m.Location.Index) //nolint:gosec // Foreman rack positions are small integers
		}

		importMiners = append(importMiners, im)
	}

	importGroups := make([]fleetimport.ImportGroup, 0, len(groups))
	for _, g := range groups {
		importGroups = append(importGroups, fleetimport.ImportGroup{
			SourceID: fmt.Sprintf("%d", g.ID),
			Name:     g.Name,
		})
	}

	importRacks := make([]fleetimport.ImportRack, 0, len(racks))
	for _, r := range racks {
		ir := fleetimport.ImportRack{
			SourceID: fmt.Sprintf("%d", r.ID),
			Name:     r.Name,
		}
		if r.GroupID != nil {
			ir.GroupID = fmt.Sprintf("%d", *r.GroupID)
			if parentGroup, ok := groupByID[*r.GroupID]; ok {
				ir.Location = parentGroup.Name
			}
		}
		importRacks = append(importRacks, ir)
	}

	return &fleetimport.ImportData{
		Miners: importMiners,
		Groups: importGroups,
		Racks:  importRacks,
	}
}

// normalizeForemanClients normalizes the data of each Foreman client and puts
// the results together. A rack or group that has the same name in two Foreman
// clients becomes one rack or group in Fleet, as it does when the clients are
// imported one after the other.
func normalizeForemanClients(clients []foremanClientData) *fleetimport.ImportData {
	all := &fleetimport.ImportData{}
	for _, c := range clients {
		data := normalizeForemanData(c.miners, c.groups, c.racks)
		if c.scope != "" {
			scopeSiteMapIDs(data, c.scope)
		}
		all.Miners = append(all.Miners, data.Miners...)
		all.Groups = append(all.Groups, data.Groups...)
		all.Racks = append(all.Racks, data.Racks...)
	}
	return all
}

// scopeSiteMapIDs puts scope before each rack ID and group ID. Thus the miners
// of one Foreman client cannot go into a rack or group of a different client
// that has the same ID. Miner IDs do not change, because a Foreman miner ID
// identifies one miner in all clients.
func scopeSiteMapIDs(data *fleetimport.ImportData, scope string) {
	for i := range data.Miners {
		if data.Miners[i].RackID != "" {
			data.Miners[i].RackID = scope + data.Miners[i].RackID
		}
	}
	for i := range data.Groups {
		data.Groups[i].SourceID = scope + data.Groups[i].SourceID
	}
	for i := range data.Racks {
		data.Racks[i].SourceID = scope + data.Racks[i].SourceID
		if data.Racks[i].GroupID != "" {
			data.Racks[i].GroupID = scope + data.Racks[i].GroupID
		}
	}
}

const (
	// tagGroupSourcePrefix identifies the groups that come from Foreman tags.
	tagGroupSourcePrefix = "tag:"
	// tagGroupDescription tells the user where a group came from.
	tagGroupDescription = "Imported from a Foreman tag."
	// maxGroupLabelLength is the maximum length of a Fleet group label.
	maxGroupLabelLength = 100
)

// tagGroups makes one import group for each Foreman tag. The members of a
// group are the miners that have the tag. Foreman gives the tags of a miner
// as a list of names. The result is in name order, thus repeated imports give
// the same sequence of operations.
func tagGroups(miners []foreman.Miner) []fleetimport.ImportGroup {
	membersByTag := make(map[string][]string)
	for _, m := range miners {
		sourceID := fmt.Sprintf("%d", m.ID)
		seen := make(map[string]bool, len(m.Tags))
		for _, tag := range m.Tags {
			name := strings.TrimSpace(tag)
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			if utf8.RuneCountInString(name) > maxGroupLabelLength {
				slog.Warn("Foreman tag is too long for a group label", "tag_length", utf8.RuneCountInString(name))
				continue
			}
			membersByTag[name] = append(membersByTag[name], sourceID)
		}
	}

	names := make([]string, 0, len(membersByTag))
	for name := range membersByTag {
		names = append(names, name)
	}
	sort.Strings(names)

	groups := make([]fleetimport.ImportGroup, 0, len(names))
	for _, name := range names {
		groups = append(groups, fleetimport.ImportGroup{
			SourceID:       tagGroupSourcePrefix + name,
			Name:           name,
			Description:    tagGroupDescription,
			MinerSourceIDs: membersByTag[name],
			SkipIfEmpty:    true,
		})
	}
	return groups
}
