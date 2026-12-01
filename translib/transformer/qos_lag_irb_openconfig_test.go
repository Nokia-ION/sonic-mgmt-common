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

// Tests for QoS bound to a PortChannel and to the VLAN of an IRB interface:
//
//	/qos/interfaces/interface[interface-id=PortChannelN|VlanN]/input/classifiers
//	/qos/interfaces/interface[interface-id=PortChannelN|VlanN]/input/scheduler-policy
//
// A map classifier lands in PORT_QOS_MAP under the PortChannel or VLAN key,
// which orchagent sets on the member ports. An ACL-backed classifier or a
// policer puts the PortChannel or VLAN in the ACL table's ports, which aclorch
// binds as a LAG or VLAN bind point.

import (
	"testing"
	"time"

	"github.com/Azure/sonic-mgmt-common/translib/db"
	"github.com/Azure/sonic-mgmt-common/translib/tlerr"
)

const (
	qosLagIntf = "PortChannel10"
	qosIrbIntf = "Vlan100"
)

func qosLagIrbPreload() map[string]interface{} {
	m := qosRwPreloadFwdGroup()
	m["PORTCHANNEL"] = map[string]interface{}{qosLagIntf: map[string]interface{}{
		"admin_status": "up",
		"mtu":          "9100",
	}}
	m["VLAN"] = map[string]interface{}{qosIrbIntf: map[string]interface{}{
		"vlanid": "100",
	}}
	return m
}

func qosLagIrbCleanupTbl() map[string]interface{} {
	m := qosClsCleanupTbl()
	m["PORT_QOS_MAP"] = map[string]interface{}{qosLagIntf: "", qosIrbIntf: ""}
	m["PORTCHANNEL"] = map[string]interface{}{qosLagIntf: ""}
	m["VLAN"] = map[string]interface{}{qosIrbIntf: ""}
	return m
}

// Test_qos_dscp_classifier_on_lag_and_irb binds a DSCP classifier to a
// PortChannel and to an IRB VLAN, as PRD 4.15.1 asks for both.
func Test_qos_dscp_classifier_on_lag_and_irb(t *testing.T) {
	cleanuptbl := qosLagIrbCleanupTbl()
	unloadDB(db.ConfigDB, cleanuptbl)
	loadDB(db.ConfigDB, qosLagIrbPreload())
	time.Sleep(1 * time.Second)

	url_body_json := `{"openconfig-qos:classifier":[{
		"name":"` + qosClsDscp + `",
		"config":{"name":"` + qosClsDscp + `","type":"IPV4"},
		"terms":{"term":[{
			"id":"ef",
			"config":{"id":"ef"},
			"conditions":{"ipv4":{"config":{"dscp":46}}},
			"actions":{"config":{"target-group":"` + qosRwFg2 + `"}}
		}]}
	}]}`
	t.Run("Set classifier", processSetRequest(qosRwClassifiersUrl, url_body_json, "PATCH", false, nil))
	time.Sleep(1 * time.Second)

	bind_body_json := `{"openconfig-qos:classifier":[{
		"type":"IPV4",
		"config":{"type":"IPV4","name":"` + qosClsDscp + `"}}]}`
	expected_get_json := `{"openconfig-qos:classifiers":{"classifier":[{
		"type":"IPV4",
		"config":{"type":"IPV4","name":"` + qosClsDscp + `"},
		"state":{"type":"IPV4","name":"` + qosClsDscp + `"}}]}}`

	for _, intf := range []string{qosLagIntf, qosIrbIntf} {
		t.Log("\n\n+++++++++++++ Bind on " + intf + " ++++++++++++")
		t.Run("Bind on "+intf, processSetRequest(qosRwIntfClassifiersUrl(intf),
			bind_body_json, "PATCH", false, nil))
		time.Sleep(1 * time.Second)

		expected_map := map[string]interface{}{"PORT_QOS_MAP": map[string]interface{}{
			intf: map[string]interface{}{"dscp_to_tc_map": qosClsDscp}}}
		t.Run("Verify bound on "+intf, verifyDbResult(rclient, "PORT_QOS_MAP|"+intf, expected_map, false))
		t.Run("Get binding on "+intf, processGetRequest(qosRwIntfClassifiersUrl(intf),
			nil, expected_get_json, false))

		t.Run("Unbind on "+intf, processDeleteRequest(qosRwIntfClassifiersUrl(intf), false))
		time.Sleep(1 * time.Second)
		t.Run("Verify unbound on "+intf, processGetRequest(qosRwIntfClassifiersUrl(intf),
			nil, emptyJson, false))
		// No NULL placeholder may stay behind to outlive the PortChannel or VLAN.
		t.Run("Verify row removed on "+intf, verifyDbResult(rclient, "PORT_QOS_MAP|"+intf,
			map[string]interface{}{}, false))
	}

	unloadDB(db.ConfigDB, cleanuptbl)
	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

// Test_qos_policer_on_lag_and_irb binds an ingress policer to a PortChannel and
// to an IRB VLAN, as PRD 4.15.5 asks for both.
func Test_qos_policer_on_lag_and_irb(t *testing.T) {
	cleanuptbl := qosPolCleanupTbl(qosPolClsV4)
	for tbl, keys := range qosLagIrbCleanupTbl() {
		if _, ok := cleanuptbl[tbl]; !ok {
			cleanuptbl[tbl] = keys
		}
	}
	unloadDB(db.ConfigDB, cleanuptbl)
	loadDB(db.ConfigDB, qosLagIrbPreload())
	loadDB(db.ConfigDB, qosPolPreloadPolicer(qosPolClsV4))
	time.Sleep(1 * time.Second)

	url_body_json := `{"config":{"name":"` + qosPolSp + `"}}`
	t.Run("Bind on "+qosLagIntf, processSetRequest(qosPolBindUrl(qosLagIntf), url_body_json, "PATCH", false, nil))
	t.Run("Bind on "+qosIrbIntf, processSetRequest(qosPolBindUrl(qosIrbIntf), url_body_json, "PATCH", false, nil))
	time.Sleep(1 * time.Second)

	expected_map := map[string]interface{}{"ACL_TABLE": map[string]interface{}{
		qosPolClsV4: map[string]interface{}{
			"type":        "QOS_POLICER_V4",
			"stage":       "INGRESS",
			"policy_desc": "OpenConfig QoS classifier " + qosPolClsV4,
			"ports@":      qosLagIntf + "," + qosIrbIntf,
		}}}
	t.Run("Verify both bound", verifyDbResult(rclient, "ACL_TABLE|"+qosPolClsV4, expected_map, false))

	expected_get_json := `{"openconfig-qos:scheduler-policy":{"config":{"name":"` + qosPolSp +
		`"},"state":{"name":"` + qosPolSp + `"}}}`
	t.Run("Get binding on "+qosIrbIntf, processGetRequest(qosPolBindUrl(qosIrbIntf), nil, expected_get_json, false))

	t.Run("Unbind on "+qosIrbIntf, processDeleteRequest(qosPolBindUrl(qosIrbIntf), false))
	time.Sleep(1 * time.Second)
	t.Run("Verify "+qosIrbIntf+" unbound", processGetRequest(qosPolBindUrl(qosIrbIntf), nil, emptyJson, false))
	t.Run("Get binding on "+qosLagIntf, processGetRequest(qosPolBindUrl(qosLagIntf), nil, expected_get_json, false))

	unloadDB(db.ConfigDB, cleanuptbl)
	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

// Test_qos_egress_on_irb_rejected checks that an IRB VLAN takes no egress QoS,
// which belongs on the member ports' queues.
func Test_qos_egress_on_irb_rejected(t *testing.T) {
	cleanuptbl := qosLagIrbCleanupTbl()
	unloadDB(db.ConfigDB, cleanuptbl)
	loadDB(db.ConfigDB, qosLagIrbPreload())
	time.Sleep(1 * time.Second)

	url := "/openconfig-qos:qos/interfaces/interface[interface-id=" + qosIrbIntf + "]/output/scheduler-policy"
	url_body_json := `{"openconfig-qos:scheduler-policy":{"config":{"name":"SP_UT_IRB"}}}`
	expected_err := tlerr.NotSupportedError{Format: "Egress QoS is not supported on VLAN interface " + qosIrbIntf}
	t.Run("Set egress scheduler on IRB", processSetRequest(url, url_body_json, "PATCH", true, expected_err))

	unloadDB(db.ConfigDB, cleanuptbl)
	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}
