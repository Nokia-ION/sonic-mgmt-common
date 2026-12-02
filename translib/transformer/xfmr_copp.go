////////////////////////////////////////////////////////////////////////////////
//                                                                            //
//  Copyright 2026 Nokia.                                                     //
//                                                                            //
//  Licensed under the Apache License, Version 2.0 (the "License");           //
//  you may not use this file except in compliance with the License.          //
//  You may obtain a copy of the License at                                   //
//                                                                            //
//     http://www.apache.org/licenses/LICENSE-2.0                             //
//                                                                            //
//  Unless required by applicable law or agreed to in writing, software        //
//  distributed under the License is distributed on an "AS IS" BASIS,         //
//  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or           //
//  implied.                                                                  //
//  See the License for the specific language governing permissions and       //
//  limitations under the License.                                            //
//                                                                            //
////////////////////////////////////////////////////////////////////////////////

package transformer

import (
	"encoding/json"
	"os"
	"strings"

	"github.com/Azure/sonic-mgmt-common/translib/db"
	"github.com/Azure/sonic-mgmt-common/translib/tlerr"
)

const coppGroupTbl = "COPP_GROUP"

// coppInitFile holds the CoPP groups coppmgrd starts from. coppmgrd lays the
// CONFIG_DB row of a group over the group in this file field by field.
var coppInitFile = "/etc/sonic/copp_cfg.json"

// coppGroupMandatory are the fields the sonic-copp model of sonic-yang-models,
// which config reload validates against, requires of every COPP_GROUP row.
var coppGroupMandatory = []string{"trap_action", "meter_type", "mode"}

func init() {
	sonicTableFillers[coppGroupTbl] = coppGroupFill
}

// coppInitGroups reads the COPP_GROUP entries of coppInitFile. A file that is
// missing or does not parse yields none.
func coppInitGroups() map[string]map[string]string {
	data, err := os.ReadFile(coppInitFile)
	if err != nil {
		return nil
	}
	var cfg struct {
		CoppGroup map[string]map[string]string `json:"COPP_GROUP"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil
	}
	return cfg.CoppGroup
}

// coppFieldApplies reports whether a COPP_GROUP field is valid under the
// policer mode, as the when statements of the sonic-copp model have it.
func coppFieldApplies(field, mode string) bool {
	switch field {
	case "pir":
		return mode == "tr_tcm"
	case "pbs", "yellow_action":
		return mode == "sr_tcm" || mode == "tr_tcm"
	}
	return true
}

// coppGroupFill completes the COPP_GROUP rows of a request with the values of
// the group in coppInitFile. coppmgrd would apply those values anyway, and
// writing them makes the saved row carry every field config reload requires,
// rather than the override alone. Anything but a replace of the row merges into
// the row in CONFIG_DB, so the fields that row has are left to it.
func coppGroupFill(d *db.DB, oper Operation, rows map[string]db.Value) error {
	initGroups := coppInitGroups()
	for name, row := range rows {
		current := map[string]string{}
		if oper != REPLACE && d != nil {
			if entry, err := d.GetEntry(&db.TableSpec{Name: coppGroupTbl}, db.Key{Comp: []string{name}}); err == nil {
				current = entry.Field
			}
		}
		initGroup := initGroups[name]

		mode := row.Field["mode"]
		if mode == "" {
			mode = current["mode"]
		}
		if mode == "" {
			mode = initGroup["mode"]
		}

		for field, value := range initGroup {
			if _, ok := row.Field[field]; ok {
				continue
			}
			if _, ok := current[field]; ok {
				continue
			}
			if coppFieldApplies(field, mode) {
				row.Field[field] = value
			}
		}
		if len(row.Field) > 1 {
			delete(row.Field, "NULL")
		}

		var missing []string
		for _, field := range coppGroupMandatory {
			if row.Field[field] == "" && current[field] == "" {
				missing = append(missing, field)
			}
		}
		if len(missing) > 0 {
			return tlerr.InvalidArgs("CoPP group %v needs %v, which neither the request nor %v sets",
				name, strings.Join(missing, ", "), coppInitFile)
		}
	}
	return nil
}
