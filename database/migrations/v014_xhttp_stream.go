package migrations

import (
	"github.com/alireza0/x-ui/xray"

	"gorm.io/gorm"
)

// migrateV014XHTTPStream removes XHTTP settings Xray-core does not accept and
// that keep all of Xray from starting: the stray session ID keys the forms
// wrote (the core reads sessionIDPlacement/sessionIDKey), a refused
// uplinkDataPlacement ("query", or header/cookie outside packet-up), and the
// old "sessionPlacement" copies under downloadSettings.
func migrateV014XHTTPStream(db *gorm.DB) error {
	return rewriteStreamSettings(db, func(stream map[string]any) bool {
		session := xray.DropLegacyXHTTPSessionKeys(stream)
		uplink := xray.FixUplinkDataPlacement(stream)
		return session || uplink
	})
}
