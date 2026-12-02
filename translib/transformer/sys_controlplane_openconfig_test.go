////////////////////////////////////////////////////////////////////////////////
//                                                                            //
//  Copyright 2026 Nokia                                                      //
//                                                                            //
//  Licensed under the Apache License, Version 2.0 (the "License");           //
//  you may not use this file except in compliance with the License.          //
//  You may obtain a copy of the License at                                   //
//                                                                            //
//     http://www.apache.org/licenses/LICENSE-2.0                             //
//                                                                            //
//  Unless required by applicable law or agreed to in writing, software       //
//  distributed under the License is distributed on an "AS IS" BASIS,         //
//  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.  //
//  See the License for the specific language governing permissions and       //
//  limitations under the License.                                            //
//                                                                            //
////////////////////////////////////////////////////////////////////////////////

//go:build testapp
// +build testapp

package transformer_test

// Tests for an ACL set bound to the control plane through
// /system/control-plane-traffic/ingress/acl. See xfmr_sys_controlplane.go.

import (
	"context"
	"testing"
	"time"

	"github.com/Azure/sonic-mgmt-common/translib/db"
)

const (
	cpTestAclKey  = "CPT_ACL_ACL_IPV4"
	cpTestOid     = "oid:0x9000000000c97"
	cpTestBindUrl = "/openconfig-system:system/openconfig-system-controlplane:control-plane-traffic/ingress/acl/acl-set[set-name=CPT-ACL][type=ACL_IPV4]"
)

func cpTestBindJson(intf string) string {
	return `{"openconfig-system-controlplane:acl-set":[{"set-name":"CPT-ACL","type":"ACL_IPV4",
		"config":{"set-name":"CPT-ACL","type":"ACL_IPV4","bind-interfaces":["` + intf + `"]}}]}`
}

func cpTestCleanup() {
	unloadDB(db.ConfigDB, map[string]interface{}{
		"ACL_RULE":          map[string]interface{}{cpTestAclKey + "|RULE_10": "", cpTestAclKey + "|DEFAULT_RULE": ""},
		"ACL_TABLE":         map[string]interface{}{cpTestAclKey: ""},
		"CONTROL_PLANE_ACL": map[string]interface{}{cpTestAclKey: ""},
	})
	unloadDB(db.CountersDB, map[string]interface{}{"COUNTERS": map[string]interface{}{cpTestOid: ""}})
	rclientDBNum[db.CountersDB].HDel(context.Background(), "ACL_COUNTER_RULE_MAP", cpTestAclKey+":RULE_10")
}

// cpTestLoadAcl stands up an ACL set as /openconfig-acl:acl writes it: one rule
// and the default rule that drops what the rule does not match.
func cpTestLoadAcl(aclTable map[string]interface{}) {
	loadDB(db.ConfigDB, map[string]interface{}{
		"ACL_TABLE": map[string]interface{}{cpTestAclKey: aclTable},
		"ACL_RULE": map[string]interface{}{
			cpTestAclKey + "|RULE_10": map[string]interface{}{
				"PRIORITY": "65525", "PACKET_ACTION": "FORWARD", "IP_TYPE": "IPV4ANY", "IP_PROTOCOL": "1"},
			cpTestAclKey + "|DEFAULT_RULE": map[string]interface{}{
				"PRIORITY": "1", "PACKET_ACTION": "DROP", "IP_TYPE": "ANY"},
		},
	})
}

var cpTestDefaultRule = map[string]interface{}{"ACL_RULE": map[string]interface{}{
	cpTestAclKey + "|DEFAULT_RULE": map[string]interface{}{
		"PRIORITY": "1", "PACKET_ACTION": "DROP", "IP_TYPE": "ANY"}}}

func Test_sys_controlplane_acl_lets_transit_through(t *testing.T) {
	cpTestCleanup()
	defer cpTestCleanup()
	cpTestLoadAcl(map[string]interface{}{"type": "L3", "policy_desc": "CPT-ACL"})

	t.Run("Bind to the control plane", processSetRequest(cpTestBindUrl, cpTestBindJson("Ethernet8"), "PATCH", false))
	time.Sleep(1 * time.Second)

	t.Run("Verify ACL_TABLE bound", verifyDbResult(rclient, "ACL_TABLE|"+cpTestAclKey, map[string]interface{}{
		"ACL_TABLE": map[string]interface{}{cpTestAclKey: map[string]interface{}{
			"type": "L3", "policy_desc": "CPT-ACL", "stage": "INGRESS", "ports@": "Ethernet8"}}}, false))
	t.Run("Verify the default rule is gone", verifyDbResult(rclient, "ACL_RULE|"+cpTestAclKey+"|DEFAULT_RULE",
		map[string]interface{}{}, false))

	// The ACL set is now meant to pass what it does not match, which an
	// interface binding would turn back into a drop.
	ingressUrl := "/openconfig-acl:acl/interfaces/interface[id=Ethernet0]/ingress-acl-sets/ingress-acl-set[set-name=CPT-ACL][type=ACL_IPV4]"
	t.Run("Refuse an interface binding", processSetRequest(ingressUrl,
		`{"openconfig-acl:config":{"set-name":"CPT-ACL","type":"ACL_IPV4"}}`, "POST", true))

	t.Run("Unbind from the control plane", processDeleteRequest(cpTestBindUrl, false))
	time.Sleep(1 * time.Second)

	t.Run("Verify the default rule is back", verifyDbResult(rclient, "ACL_RULE|"+cpTestAclKey+"|DEFAULT_RULE",
		cpTestDefaultRule, false))
}

func Test_sys_controlplane_acl_refuses_data_plane_set(t *testing.T) {
	cpTestCleanup()
	defer cpTestCleanup()
	cpTestLoadAcl(map[string]interface{}{"type": "L3", "stage": "INGRESS", "ports@": "Ethernet0"})

	t.Run("Refuse a set bound to an interface", processSetRequest(cpTestBindUrl, cpTestBindJson("Ethernet8"), "PATCH", true))
	time.Sleep(1 * time.Second)

	t.Run("Verify the default rule stays", verifyDbResult(rclient, "ACL_RULE|"+cpTestAclKey+"|DEFAULT_RULE",
		cpTestDefaultRule, false))
}

func Test_sys_controlplane_acl_matched_packets(t *testing.T) {
	cpTestCleanup()
	defer cpTestCleanup()
	cpTestLoadAcl(map[string]interface{}{"type": "L3"})

	t.Run("Bind to the control plane", processSetRequest(cpTestBindUrl, cpTestBindJson("Ethernet8"), "PATCH", false))
	time.Sleep(1 * time.Second)

	stateUrl := cpTestBindUrl + "/acl-entries/acl-entry[sequence-id=10]/state"
	t.Run("Counters read zero before the first poll", processGetRequest(stateUrl, nil,
		`{"openconfig-system-controlplane:state":{"matched-octets":"0","matched-packets":"0","sequence-id":10}}`, false))

	rclientDBNum[db.CountersDB].HSet(context.Background(), "ACL_COUNTER_RULE_MAP", cpTestAclKey+":RULE_10", cpTestOid)
	loadDB(db.CountersDB, map[string]interface{}{"COUNTERS": map[string]interface{}{cpTestOid: map[string]interface{}{
		"SAI_ACL_COUNTER_ATTR_PACKETS": "42", "SAI_ACL_COUNTER_ATTR_BYTES": "4200"}}})

	t.Run("Get matched packets", processGetRequest(stateUrl, nil,
		`{"openconfig-system-controlplane:state":{"matched-octets":"4200","matched-packets":"42","sequence-id":10}}`, false))

	t.Run("Unbind from the control plane", processDeleteRequest(cpTestBindUrl, false))
	time.Sleep(1 * time.Second)
}
