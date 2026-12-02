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
	"testing"

	"github.com/Azure/sonic-mgmt-common/translib/tlerr"
)

func TestPickEgressBufferPool(t *testing.T) {
	tests := []struct {
		name    string
		pools   map[string]string
		want    string
		wantErr bool
	}{
		{
			name:  "default_egress",
			pools: map[string]string{"default_egress": "egress", "egress_lossy_pool": "egress", "ingress_lossless_pool": "ingress"},
			want:  "default_egress",
		},
		{
			name:  "lossy",
			pools: map[string]string{"egress_lossless_pool": "egress", "egress_lossy_pool": "egress"},
			want:  "egress_lossy_pool",
		},
		{
			name:  "only egress pool",
			pools: map[string]string{"ingress_lossless_pool": "ingress", "egress_pool": "egress"},
			want:  "egress_pool",
		},
		{
			// default_egress of the ingress type is not an egress pool.
			name:    "no egress pool",
			pools:   map[string]string{"default_egress": "ingress"},
			wantErr: true,
		},
		{
			name:    "no pool",
			pools:   map[string]string{},
			wantErr: true,
		},
		{
			name:    "several egress pools",
			pools:   map[string]string{"egress_pool_a": "egress", "egress_pool_b": "egress"},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := pickEgressBufferPool(tc.pools)
			if (err != nil) != tc.wantErr {
				t.Fatalf("pickEgressBufferPool(%v) error = %v, wantErr %v", tc.pools, err, tc.wantErr)
			}
			if err != nil {
				if _, ok := err.(tlerr.InvalidArgsError); !ok {
					t.Errorf("pickEgressBufferPool(%v) error type = %T, want tlerr.InvalidArgsError", tc.pools, err)
				}
				return
			}
			if got != tc.want {
				t.Errorf("pickEgressBufferPool(%v) = %q, want %q", tc.pools, got, tc.want)
			}
		})
	}
}
