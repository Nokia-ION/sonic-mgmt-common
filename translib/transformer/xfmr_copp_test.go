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
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Azure/sonic-mgmt-common/translib/db"
)

const coppTestInitFile = `{
    "COPP_GROUP": {
        "default": {
            "queue": "0",
            "meter_type": "packets",
            "mode": "sr_tcm",
            "cir": "600",
            "cbs": "600",
            "red_action": "drop"
        },
        "queue4_group1": {
            "trap_action": "trap",
            "trap_priority": "4",
            "queue": "4",
            "meter_type": "packets",
            "mode": "sr_tcm",
            "cir": "6000",
            "cbs": "6000",
            "red_action": "drop"
        },
        "queue1_group1": {
            "trap_action": "trap",
            "queue": "1",
            "meter_type": "packets",
            "mode": "tr_tcm",
            "cir": "100",
            "cbs": "100",
            "pir": "200",
            "pbs": "200",
            "yellow_action": "drop",
            "red_action": "drop"
        }
    }
}`

func TestCoppGroupFill(t *testing.T) {
	path := filepath.Join(t.TempDir(), "copp_cfg.json")
	if err := os.WriteFile(path, []byte(coppTestInitFile), 0644); err != nil {
		t.Fatal(err)
	}
	saved := coppInitFile
	coppInitFile = path
	defer func() { coppInitFile = saved }()

	tests := []struct {
		name    string
		group   string
		request map[string]string
		want    map[string]string
		wantErr bool
	}{
		{
			name:    "rate override takes the rest of the group",
			group:   "queue4_group1",
			request: map[string]string{"cir": "3000", "cbs": "3000"},
			want: map[string]string{"trap_action": "trap", "trap_priority": "4", "queue": "4",
				"meter_type": "packets", "mode": "sr_tcm", "cir": "3000", "cbs": "3000", "red_action": "drop"},
		},
		{
			name:    "a new mode leaves out what it does not take",
			group:   "queue1_group1",
			request: map[string]string{"mode": "storm"},
			want: map[string]string{"trap_action": "trap", "queue": "1", "meter_type": "packets",
				"mode": "storm", "cir": "100", "cbs": "100", "red_action": "drop"},
		},
		{
			name:  "a new group carrying the mandatory fields",
			group: "queue5_group1",
			request: map[string]string{"trap_action": "trap", "meter_type": "packets", "mode": "sr_tcm",
				"cir": "500", "cbs": "500"},
			want: map[string]string{"trap_action": "trap", "meter_type": "packets", "mode": "sr_tcm",
				"cir": "500", "cbs": "500"},
		},
		{
			// The shipped default group has no trap_action.
			name:    "default group without trap_action",
			group:   "default",
			request: map[string]string{"cir": "300", "cbs": "300"},
			wantErr: true,
		},
		{
			name:    "a new group without the mandatory fields",
			group:   "queue5_group1",
			request: map[string]string{"cir": "500", "cbs": "500"},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rows := map[string]db.Value{tc.group: {Field: tc.request}}
			err := coppGroupFill(nil, UPDATE, rows)
			if (err != nil) != tc.wantErr {
				t.Fatalf("coppGroupFill(%v) error = %v, wantErr %v", tc.request, err, tc.wantErr)
			}
			if err == nil && !reflect.DeepEqual(rows[tc.group].Field, tc.want) {
				t.Errorf("coppGroupFill row = %v, want %v", rows[tc.group].Field, tc.want)
			}
		})
	}
}
