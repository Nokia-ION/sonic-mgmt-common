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

//go:build testapp
// +build testapp

package transformer_test

// Egress queue scheduling covers the OpenConfig paths:
//
//	/qos/scheduler-policies/scheduler-policy[name]/schedulers/scheduler[seq]/config/priority
//	/qos/scheduler-policies/scheduler-policy[name]/schedulers/scheduler[seq]/inputs/input[id]/config/weight
//	/qos/interfaces/interface[interface-id]/output/scheduler-policy/config/name
//
// A scheduler becomes a SCHEDULER entry keyed <policy>@<sequence>, where STRICT
// priority selects type STRICT and anything else DWRR. A sequence with several
// inputs becomes one entry per input, keyed <policy>@<sequence>@<input>, since
// SONiC attaches a scheduler to a single queue. SCHEDULER holds only what
// orchagent programs; the input itself, and the weight of a strict scheduler,
// are kept in QOS_UMF_SCHEDULER under the same key. Binding an interface is
// the scheduler name landing on that interface's QUEUE rows, which is what
// orchagent turns into a SAI scheduler on the queue.
//
// The rate of a sequence with several inputs caps them together, so it goes
// on a SCHEDULER entry of the sequence's own, keyed <policy>@<sequence>, which
// a bound interface takes as its port shaper in PORT_QOS_MAP. SAI takes no
// minimum bandwidth on a port, so the committed rate of the shaper is kept in
// QOS_UMF_SCHEDULER.
//
// Without queue-ids in the request, a scheduler's queue index is derived from
// its sequence, counting down from the highest sequence in the policy, so in a
// two scheduler policy sequence 0 drains queue 1 and sequence 1 drains queue 0.

import (
	"strconv"
	"testing"
	"time"

	"github.com/Azure/sonic-mgmt-common/translib/db"
	"github.com/Azure/sonic-mgmt-common/translib/tlerr"
	"github.com/Azure/sonic-mgmt-common/translib/transformer"
)

const (
	qosSchedSp  = "SP_UT_SCHED"
	qosSchedSp2 = "SP_UT_SCHED2"

	// The strict priority scheduler is at sequence 0 and so drains the higher
	// queue; the weighted one is at sequence 1 and drains queue 0.
	qosSchedQueueHi   = "NC1"
	qosSchedQueueHiId = "1"
	qosSchedQueueLo   = "BE1"
	qosSchedQueueLoId = "0"

	qosSchedIntf  = "Ethernet0"
	qosSchedIntf2 = "Ethernet8"

	qosSchedPolicyUrl = "/openconfig-qos:qos/scheduler-policies"
)

// qosSchedEgressBindUrl is the egress scheduler-policy binding of one interface.
func qosSchedEgressBindUrl(ifName string) string {
	return "/openconfig-qos:qos/interfaces/interface[interface-id=" + ifName +
		"]/output/scheduler-policy"
}

// qosSchedPolicyListJson is a two scheduler egress policy: strict priority on
// the high queue and a weighted share on queue 0, each with a one-rate-two-color
// shaper.
func qosSchedPolicyListJson(name string) string {
	return `[{
		"name":"` + name + `",
		"config":{"name":"` + name + `"},
		"schedulers":{"scheduler":[
		{
			"sequence":0,
			"config":{"sequence":0,"priority":"STRICT","type":"ONE_RATE_TWO_COLOR"},
			"inputs":{"input":[{"id":"` + qosSchedQueueHi + `",
				"config":{"id":"` + qosSchedQueueHi + `","input-type":"QUEUE"}}]},
			"one-rate-two-color":{"config":{"cir":"800000000"}}
		},
		{
			"sequence":1,
			"config":{"sequence":1,"type":"ONE_RATE_TWO_COLOR"},
			"inputs":{"input":[{"id":"` + qosSchedQueueLo + `",
				"config":{"id":"` + qosSchedQueueLo + `","input-type":"QUEUE","weight":"10"}}]},
			"one-rate-two-color":{"config":{"cir":"400000000"}}
		}]}
	}]`
}

// qosSchedPolicyJson wraps the policy list as the body of a write to the
// scheduler-policies container.
func qosSchedPolicyJson(name string) string {
	return `{"openconfig-qos:scheduler-policy":` + qosSchedPolicyListJson(name) + `}`
}

// qosSchedCleanupTbl lists every table an egress scheduler policy and its
// interface bindings can touch.
func qosSchedCleanupTbl() map[string]interface{} {
	schedKeys := map[string]interface{}{}
	for _, sp := range []string{qosSchedSp, qosSchedSp2} {
		for _, suffix := range []string{"@0", "@1", "@0@AF4", "@0@NC1", "@0@BE1", "@1@AF1", "@1@BE0", "@1@BE1"} {
			schedKeys[sp+suffix] = ""
		}
	}
	umfKeys := map[string]interface{}{}
	for k := range schedKeys {
		umfKeys[k] = ""
	}
	queueKeys := map[string]interface{}{}
	for _, intf := range []string{qosSchedIntf, qosSchedIntf2} {
		for qid := 0; qid <= 6; qid++ {
			queueKeys[intf+"|"+strconv.Itoa(qid)] = ""
		}
	}
	return map[string]interface{}{
		"SCHEDULER":         schedKeys,
		"QOS_UMF_SCHEDULER": umfKeys,
		"QUEUE":             queueKeys,
		"PORT_QOS_MAP":      map[string]interface{}{qosSchedIntf: "", qosSchedIntf2: ""},
	}
}

// qosSchedUnboundQueue is the expected state of a queue whose scheduler was
// cleared. Removing the last real field of a row leaves the NULL placeholder
// behind rather than dropping the row, so the assertion is that the scheduler
// field is gone rather than that the row is.
func qosSchedUnboundQueue() map[string]interface{} {
	return map[string]interface{}{"QUEUE": map[string]interface{}{
		"queue": map[string]interface{}{"NULL": "NULL"},
	}}
}

// qosSchedStrictRow is the SCHEDULER entry of the strict scheduler of
// qosSchedPolicyListJson. It carries SAI attributes only.
func qosSchedStrictRow(name string) map[string]interface{} {
	return map[string]interface{}{"SCHEDULER": map[string]interface{}{
		name + "@0": map[string]interface{}{
			"type": "STRICT",
			"cir":  "100000000",
		}}}
}

// qosSchedSetup clears leftovers and returns the teardown.
func qosSchedSetup() func() {
	cleanuptbl := qosSchedCleanupTbl()
	unloadDB(db.ConfigDB, cleanuptbl)
	return func() { unloadDB(db.ConfigDB, cleanuptbl) }
}

// qosSchedCreatePolicy installs a policy with REPLACE. A replace is what lets
// the queue name to index map be derived from the request, since the platform
// ships no queue map file and CONFIG_DB carries no QUEUE_NAME_TO_ID_MAP.
func qosSchedCreatePolicy(t *testing.T, name string) {
	t.Run("Create policy "+name,
		processSetRequest(qosSchedPolicyUrl, qosSchedPolicyJson(name), "PUT", false, nil))
	time.Sleep(1 * time.Second)
}

////////////////////////////////////////////////////////////////////////////////
// Scheduling priority
////////////////////////////////////////////////////////////////////////////////

// Test_qos_sched_priority_and_weight covers STRICT priority reaching the
// SCHEDULER type field, which orchagent turns into SAI_SCHEDULING_TYPE_STRICT,
// and a weight reaching the weight field on the DWRR scheduler beside it.
func Test_qos_sched_priority_and_weight(t *testing.T) {
	defer qosSchedSetup()()

	t.Log("\n\n+++++++++++++ STRICT priority becomes a STRICT scheduler ++++++++++++")
	qosSchedCreatePolicy(t, qosSchedSp)

	// The rate is divided by eight because SCHEDULER counts bytes while
	// OpenConfig counts bits.
	expected_map := qosSchedStrictRow(qosSchedSp)
	t.Run("Verify strict scheduler",
		verifyDbResult(rclient, "SCHEDULER|"+qosSchedSp+"@0", expected_map, false))

	expected_map = map[string]interface{}{"SCHEDULER": map[string]interface{}{
		qosSchedSp + "@1": map[string]interface{}{
			"type":   "DWRR",
			"weight": "10",
			"cir":    "50000000",
		}}}
	t.Run("Verify weighted scheduler",
		verifyDbResult(rclient, "SCHEDULER|"+qosSchedSp+"@1", expected_map, false))

	// The input is recorded beside the scheduler, out of orchagent's way.
	expected_map = map[string]interface{}{"QOS_UMF_SCHEDULER": map[string]interface{}{
		qosSchedSp + "@0": map[string]interface{}{
			"id":         qosSchedQueueHi,
			"queue":      qosSchedQueueHi,
			"input_type": "QUEUE",
		}}}
	t.Run("Verify strict scheduler input",
		verifyDbResult(rclient, "QOS_UMF_SCHEDULER|"+qosSchedSp+"@0", expected_map, false))

	expected_map = map[string]interface{}{"QOS_UMF_SCHEDULER": map[string]interface{}{
		qosSchedSp + "@1": map[string]interface{}{
			"id":         qosSchedQueueLo,
			"queue":      qosSchedQueueLo,
			"input_type": "QUEUE",
			"weight":     "10",
		}}}
	t.Run("Verify weighted scheduler input",
		verifyDbResult(rclient, "QOS_UMF_SCHEDULER|"+qosSchedSp+"@1", expected_map, false))

	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

////////////////////////////////////////////////////////////////////////////////
// Egress interface binding
////////////////////////////////////////////////////////////////////////////////

// Test_qos_sched_egress_bind_standalone covers binding an interface to a policy
// that already exists, which is how a client that defines its policies once and
// attaches ports later behaves. Every scheduler in the policy has to reach the
// matching queue of that interface, else orchagent never programs it.
func Test_qos_sched_egress_bind_standalone(t *testing.T) {
	defer qosSchedSetup()()

	t.Log("\n\n+++++++++++++ Create the policy on its own ++++++++++++")
	qosSchedCreatePolicy(t, qosSchedSp)

	expected_map := qosSchedStrictRow(qosSchedSp)
	t.Run("Verify policy exists",
		verifyDbResult(rclient, "SCHEDULER|"+qosSchedSp+"@0", expected_map, false))

	t.Log("\n\n+++++++++++++ Bind an interface in a separate request ++++++++++++")
	url_body_json := `{"config":{"name":"` + qosSchedSp + `"}}`
	t.Run("Bind policy on egress",
		processSetRequest(qosSchedEgressBindUrl(qosSchedIntf), url_body_json, "PATCH", false, nil))
	time.Sleep(1 * time.Second)

	expected_map = map[string]interface{}{"QUEUE": map[string]interface{}{
		qosSchedIntf + "|" + qosSchedQueueHiId: map[string]interface{}{
			"scheduler": qosSchedSp + "@0",
		}}}
	t.Run("Verify high queue carries the strict scheduler",
		verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|"+qosSchedQueueHiId, expected_map, false))

	expected_map = map[string]interface{}{"QUEUE": map[string]interface{}{
		qosSchedIntf + "|" + qosSchedQueueLoId: map[string]interface{}{
			"scheduler": qosSchedSp + "@1",
		}}}
	t.Run("Verify queue 0 carries the weighted scheduler",
		verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|"+qosSchedQueueLoId, expected_map, false))

	t.Log("\n\n+++++++++++++ Read the binding back ++++++++++++")
	expected_get_json := `{"openconfig-qos:config":{"name":"` + qosSchedSp + `"}}`
	t.Run("Get binding",
		processGetRequest(qosSchedEgressBindUrl(qosSchedIntf)+"/config", nil, expected_get_json, false))

	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

// Test_qos_sched_egress_rebind covers moving an interface from one policy to
// another. Every queue has to end up naming the new policy's schedulers.
func Test_qos_sched_egress_rebind(t *testing.T) {
	defer qosSchedSetup()()

	qosSchedCreatePolicy(t, qosSchedSp)
	qosSchedCreatePolicy(t, qosSchedSp2)

	t.Log("\n\n+++++++++++++ Bind the first policy ++++++++++++")
	t.Run("Bind first policy",
		processSetRequest(qosSchedEgressBindUrl(qosSchedIntf),
			`{"config":{"name":"`+qosSchedSp+`"}}`, "PATCH", false, nil))
	time.Sleep(1 * time.Second)

	expected_map := map[string]interface{}{"QUEUE": map[string]interface{}{
		qosSchedIntf + "|" + qosSchedQueueHiId: map[string]interface{}{
			"scheduler": qosSchedSp + "@0",
		}}}
	t.Run("Verify first policy bound",
		verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|"+qosSchedQueueHiId, expected_map, false))

	t.Log("\n\n+++++++++++++ Rebind to the second policy ++++++++++++")
	t.Run("Bind second policy",
		processSetRequest(qosSchedEgressBindUrl(qosSchedIntf),
			`{"config":{"name":"`+qosSchedSp2+`"}}`, "PATCH", false, nil))
	time.Sleep(1 * time.Second)

	expected_map = map[string]interface{}{"QUEUE": map[string]interface{}{
		qosSchedIntf + "|" + qosSchedQueueHiId: map[string]interface{}{
			"scheduler": qosSchedSp2 + "@0",
		}}}
	t.Run("Verify high queue moved",
		verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|"+qosSchedQueueHiId, expected_map, false))

	expected_map = map[string]interface{}{"QUEUE": map[string]interface{}{
		qosSchedIntf + "|" + qosSchedQueueLoId: map[string]interface{}{
			"scheduler": qosSchedSp2 + "@1",
		}}}
	t.Run("Verify queue 0 moved",
		verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|"+qosSchedQueueLoId, expected_map, false))

	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

// Test_qos_sched_egress_bind_clears_stale_queue covers a queue that an earlier
// policy bound but the incoming one does not drain. Leaving it behind would keep
// the interface attached to a scheduler nothing references any more.
func Test_qos_sched_egress_bind_clears_stale_queue(t *testing.T) {
	cleanuptbl := qosSchedCleanupTbl()
	staleKey := qosSchedIntf + "|3"
	cleanuptbl["QUEUE"].(map[string]interface{})[staleKey] = ""
	unloadDB(db.ConfigDB, cleanuptbl)
	defer unloadDB(db.ConfigDB, cleanuptbl)

	loadDB(db.ConfigDB, map[string]interface{}{"QUEUE": map[string]interface{}{
		staleKey: map[string]interface{}{"scheduler": "SP_UT_OLD@0"},
	}})

	qosSchedCreatePolicy(t, qosSchedSp)

	t.Log("\n\n+++++++++++++ Binding clears a queue the policy does not drain ++++++++++++")
	t.Run("Bind policy",
		processSetRequest(qosSchedEgressBindUrl(qosSchedIntf),
			`{"config":{"name":"`+qosSchedSp+`"}}`, "PATCH", false, nil))
	time.Sleep(1 * time.Second)

	expected_map := map[string]interface{}{"QUEUE": map[string]interface{}{
		qosSchedIntf + "|" + qosSchedQueueHiId: map[string]interface{}{
			"scheduler": qosSchedSp + "@0",
		}}}
	t.Run("Verify new binding applied",
		verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|"+qosSchedQueueHiId, expected_map, false))

	t.Run("Verify stale queue cleared",
		verifyDbResult(rclient, "QUEUE|"+staleKey, qosSchedUnboundQueue(), false))

	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

// Test_qos_sched_egress_unbind covers removing the binding, which has to clear
// the scheduler from every queue of that interface.
func Test_qos_sched_egress_unbind(t *testing.T) {
	defer qosSchedSetup()()

	qosSchedCreatePolicy(t, qosSchedSp)
	t.Run("Bind policy",
		processSetRequest(qosSchedEgressBindUrl(qosSchedIntf),
			`{"config":{"name":"`+qosSchedSp+`"}}`, "PATCH", false, nil))
	time.Sleep(1 * time.Second)

	t.Log("\n\n+++++++++++++ Unbinding clears every queue ++++++++++++")
	t.Run("Unbind policy", processDeleteRequest(qosSchedEgressBindUrl(qosSchedIntf), false))
	time.Sleep(1 * time.Second)

	t.Run("Verify high queue cleared",
		verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|"+qosSchedQueueHiId, qosSchedUnboundQueue(), false))
	t.Run("Verify queue 0 cleared",
		verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|"+qosSchedQueueLoId, qosSchedUnboundQueue(), false))

	// The policy itself outlives the binding.
	expected_map := qosSchedStrictRow(qosSchedSp)
	t.Run("Verify policy survives",
		verifyDbResult(rclient, "SCHEDULER|"+qosSchedSp+"@0", expected_map, false))

	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

// Test_qos_sched_egress_bind_other_interface covers unbinding one interface
// while a second stays bound to the same policy.
func Test_qos_sched_egress_bind_other_interface(t *testing.T) {
	defer qosSchedSetup()()

	qosSchedCreatePolicy(t, qosSchedSp)
	for _, intf := range []string{qosSchedIntf, qosSchedIntf2} {
		t.Run("Bind "+intf,
			processSetRequest(qosSchedEgressBindUrl(intf),
				`{"config":{"name":"`+qosSchedSp+`"}}`, "PATCH", false, nil))
	}
	time.Sleep(1 * time.Second)

	t.Log("\n\n+++++++++++++ Unbinding one leaves the other ++++++++++++")
	t.Run("Unbind first", processDeleteRequest(qosSchedEgressBindUrl(qosSchedIntf), false))
	time.Sleep(1 * time.Second)

	t.Run("Verify first cleared",
		verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|"+qosSchedQueueHiId, qosSchedUnboundQueue(), false))

	expected_map := map[string]interface{}{"QUEUE": map[string]interface{}{
		qosSchedIntf2 + "|" + qosSchedQueueHiId: map[string]interface{}{
			"scheduler": qosSchedSp + "@0",
		}}}
	t.Run("Verify second still bound",
		verifyDbResult(rclient, "QUEUE|"+qosSchedIntf2+"|"+qosSchedQueueHiId, expected_map, false))

	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

// Test_qos_sched_egress_bind_same_request covers a policy and its interface
// binding arriving together. The scheduler-policy transformer already binds
// interfaces it finds in the request tree, so the interface side has to defer to
// it rather than reject a policy that CONFIG_DB has not seen yet.
func Test_qos_sched_egress_bind_same_request(t *testing.T) {
	defer qosSchedSetup()()

	t.Log("\n\n+++++++++++++ Create and bind in one request ++++++++++++")
	url_body_json := `{
		"openconfig-qos:scheduler-policies":{"scheduler-policy":` + qosSchedPolicyListJson(qosSchedSp) + `},
		"openconfig-qos:interfaces":{"interface":[{
			"interface-id":"` + qosSchedIntf + `",
			"config":{"interface-id":"` + qosSchedIntf + `"},
			"output":{"scheduler-policy":{"config":{"name":"` + qosSchedSp + `"}}}
		}]}}`
	t.Run("Create and bind together",
		processSetRequest("/openconfig-qos:qos", url_body_json, "PATCH", false, nil))
	time.Sleep(1 * time.Second)

	expected_map := map[string]interface{}{"QUEUE": map[string]interface{}{
		qosSchedIntf + "|" + qosSchedQueueHiId: map[string]interface{}{
			"scheduler": qosSchedSp + "@0",
		}}}
	t.Run("Verify high queue bound",
		verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|"+qosSchedQueueHiId, expected_map, false))

	expected_map = map[string]interface{}{"QUEUE": map[string]interface{}{
		qosSchedIntf + "|" + qosSchedQueueLoId: map[string]interface{}{
			"scheduler": qosSchedSp + "@1",
		}}}
	t.Run("Verify queue 0 bound",
		verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|"+qosSchedQueueLoId, expected_map, false))

	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

// Test_qos_sched_egress_rebind_same_request covers a rebind where the incoming
// policy is defined by the same request. The interface side cannot resolve that
// policy from CONFIG_DB, but the rows the previous policy owned still have to be
// cleared, or the interface stays attached to a policy it no longer names.
func Test_qos_sched_egress_rebind_same_request(t *testing.T) {
	cleanuptbl := qosSchedCleanupTbl()
	staleKey := qosSchedIntf + "|3"
	cleanuptbl["QUEUE"].(map[string]interface{})[staleKey] = ""
	unloadDB(db.ConfigDB, cleanuptbl)
	defer unloadDB(db.ConfigDB, cleanuptbl)

	// A queue the first policy drained that the second one does not.
	loadDB(db.ConfigDB, map[string]interface{}{"QUEUE": map[string]interface{}{
		staleKey: map[string]interface{}{"scheduler": qosSchedSp + "@2"},
	}})
	qosSchedCreatePolicy(t, qosSchedSp)
	t.Run("Bind first policy",
		processSetRequest(qosSchedEgressBindUrl(qosSchedIntf),
			`{"config":{"name":"`+qosSchedSp+`"}}`, "PATCH", false, nil))
	time.Sleep(1 * time.Second)

	t.Log("\n\n+++++++++++++ Rebind to a policy defined in the same request ++++++++++++")
	url_body_json := `{
		"openconfig-qos:scheduler-policies":{"scheduler-policy":` + qosSchedPolicyListJson(qosSchedSp2) + `},
		"openconfig-qos:interfaces":{"interface":[{
			"interface-id":"` + qosSchedIntf + `",
			"config":{"interface-id":"` + qosSchedIntf + `"},
			"output":{"scheduler-policy":{"config":{"name":"` + qosSchedSp2 + `"}}}
		}]}}`
	t.Run("Create and rebind together",
		processSetRequest("/openconfig-qos:qos", url_body_json, "PATCH", false, nil))
	time.Sleep(1 * time.Second)

	expected_map := map[string]interface{}{"QUEUE": map[string]interface{}{
		qosSchedIntf + "|" + qosSchedQueueHiId: map[string]interface{}{
			"scheduler": qosSchedSp2 + "@0",
		}}}
	t.Run("Verify high queue moved",
		verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|"+qosSchedQueueHiId, expected_map, false))

	t.Run("Verify stale queue cleared",
		verifyDbResult(rclient, "QUEUE|"+staleKey, qosSchedUnboundQueue(), false))

	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

////////////////////////////////////////////////////////////////////////////////
// Sequences feeding several queues
////////////////////////////////////////////////////////////////////////////////

// qosSchedFpPolicyJson is the shape of policy featureprofiles programs: a
// weighted sequence feeding several queues without naming a scheduler type, and
// a strict sequence feeding two queues whose inputs still carry a weight.
func qosSchedFpPolicyJson(name string) string {
	return `{"openconfig-qos:scheduler-policy":[{
		"name":"` + name + `",
		"config":{"name":"` + name + `"},
		"schedulers":{"scheduler":[
		{
			"sequence":0,
			"config":{"sequence":0,"priority":"STRICT"},
			"inputs":{"input":[
				{"id":"AF4","config":{"id":"AF4","input-type":"QUEUE","queue":"AF4","weight":"99"}},
				{"id":"NC1","config":{"id":"NC1","input-type":"QUEUE","queue":"NC1","weight":"100"}}]}
		},
		{
			"sequence":1,
			"config":{"sequence":1},
			"inputs":{"input":[
				{"id":"BE1","config":{"id":"BE1","input-type":"QUEUE","queue":"BE1","weight":"1"}},
				{"id":"BE0","config":{"id":"BE0","input-type":"QUEUE","queue":"BE0","weight":"2"}},
				{"id":"AF1","config":{"id":"AF1","input-type":"QUEUE","queue":"AF1","weight":"4"}}]}
		}]}
	}]}`
}

// qosSchedPolicyInputUrl is one input of one scheduler of a policy.
func qosSchedPolicyInputUrl(name string, seq string, id string) string {
	return qosSchedPolicyUrl + "/scheduler-policy[name=" + name + "]/schedulers/scheduler[sequence=" + seq +
		"]/inputs/input[id=" + id + "]"
}

// Test_qos_sched_multi_input covers a sequence with several inputs, each of
// which needs a scheduler of its own with its own weight, a strict sequence
// whose inputs carry a weight SAI does not take, and a scheduler with no type,
// which gets no shaper. All of it has to read back as configured.
func Test_qos_sched_multi_input(t *testing.T) {
	defer qosSchedSetup()()

	t.Log("\n\n+++++++++++++ One scheduler per input ++++++++++++")
	t.Run("Create policy",
		processSetRequest(qosSchedPolicyUrl, qosSchedFpPolicyJson(qosSchedSp), "PUT", false, nil))
	time.Sleep(1 * time.Second)

	for _, id := range []string{"AF4", "NC1"} {
		expected_map := map[string]interface{}{"SCHEDULER": map[string]interface{}{
			qosSchedSp + "@0@" + id: map[string]interface{}{"type": "STRICT"}}}
		t.Run("Verify strict scheduler of "+id,
			verifyDbResult(rclient, "SCHEDULER|"+qosSchedSp+"@0@"+id, expected_map, false))
	}
	expected_map := map[string]interface{}{"SCHEDULER": map[string]interface{}{
		qosSchedSp + "@1@BE0": map[string]interface{}{"type": "DWRR", "weight": "2"}}}
	t.Run("Verify weighted scheduler of BE0",
		verifyDbResult(rclient, "SCHEDULER|"+qosSchedSp+"@1@BE0", expected_map, false))

	expected_map = map[string]interface{}{"QOS_UMF_SCHEDULER": map[string]interface{}{
		qosSchedSp + "@0@AF4": map[string]interface{}{
			"id": "AF4", "queue": "AF4", "input_type": "QUEUE", "weight": "99"}}}
	t.Run("Verify strict input keeps its weight",
		verifyDbResult(rclient, "QOS_UMF_SCHEDULER|"+qosSchedSp+"@0@AF4", expected_map, false))

	t.Run("Verify no scheduler for the whole sequence",
		verifyDbResult(rclient, "SCHEDULER|"+qosSchedSp+"@0", map[string]interface{}{}, false))

	t.Log("\n\n+++++++++++++ Queues sharing a sequence keep distinct ids ++++++++++++")
	t.Run("Bind policy",
		processSetRequest(qosSchedEgressBindUrl(qosSchedIntf),
			`{"config":{"name":"`+qosSchedSp+`"}}`, "PATCH", false, nil))
	time.Sleep(1 * time.Second)
	for id, qid := range map[string]string{"BE1": "0", "BE0": "1", "AF1": "2", "AF4": "5", "NC1": "6"} {
		seq := "1"
		if id == "AF4" || id == "NC1" {
			seq = "0"
		}
		expected_map := map[string]interface{}{"QUEUE": map[string]interface{}{
			qosSchedIntf + "|" + qid: map[string]interface{}{"scheduler": qosSchedSp + "@" + seq + "@" + id}}}
		t.Run("Verify queue "+id+" on hardware queue "+qid,
			verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|"+qid, expected_map, false))
	}

	t.Log("\n\n+++++++++++++ Read back ++++++++++++")
	t.Run("Get strict input state",
		processGetRequest(qosSchedPolicyInputUrl(qosSchedSp, "0", "AF4")+"/state", nil,
			`{"openconfig-qos:state":{"id":"AF4","input-type":"QUEUE","queue":"AF4","weight":"99"}}`, false))
	t.Run("Get weighted input state",
		processGetRequest(qosSchedPolicyInputUrl(qosSchedSp, "1", "BE0")+"/state", nil,
			`{"openconfig-qos:state":{"id":"BE0","input-type":"QUEUE","queue":"BE0","weight":"2"}}`, false))
	t.Run("Get strict scheduler state",
		processGetRequest(qosSchedPolicyUrl+"/scheduler-policy[name="+qosSchedSp+"]/schedulers/scheduler[sequence=0]/state", nil,
			`{"openconfig-qos:state":{"priority":"STRICT","sequence":0}}`, false))

	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

// Test_qos_sched_split_sequence_rebinds_queue covers a single input sequence
// gaining a second input. Its scheduler is renamed to the per input form, so a
// queue already bound to the old name has to follow, or deleting the old
// scheduler fails while the queue still names it.
func Test_qos_sched_split_sequence_rebinds_queue(t *testing.T) {
	defer qosSchedSetup()()

	qosSchedCreatePolicy(t, qosSchedSp)
	t.Run("Bind policy",
		processSetRequest(qosSchedEgressBindUrl(qosSchedIntf),
			`{"config":{"name":"`+qosSchedSp+`"}}`, "PATCH", false, nil))
	time.Sleep(1 * time.Second)

	t.Log("\n\n+++++++++++++ Sequence 1 gains a second input ++++++++++++")
	url_body_json := `{"openconfig-qos:scheduler-policy":[{
		"name":"` + qosSchedSp + `",
		"config":{"name":"` + qosSchedSp + `"},
		"schedulers":{"scheduler":[
		{
			"sequence":0,
			"config":{"sequence":0,"priority":"STRICT"},
			"inputs":{"input":[{"id":"` + qosSchedQueueHi + `",
				"config":{"id":"` + qosSchedQueueHi + `","input-type":"QUEUE"}}]}
		},
		{
			"sequence":1,
			"config":{"sequence":1},
			"inputs":{"input":[
				{"id":"BE1","config":{"id":"BE1","input-type":"QUEUE","weight":"10"}},
				{"id":"BE0","config":{"id":"BE0","input-type":"QUEUE","weight":"20"}}]}
		}]}
	}]}`
	t.Run("Replace policy",
		processSetRequest(qosSchedPolicyUrl, url_body_json, "PUT", false, nil))
	time.Sleep(1 * time.Second)

	t.Run("Verify old scheduler removed",
		verifyDbResult(rclient, "SCHEDULER|"+qosSchedSp+"@1", map[string]interface{}{}, false))

	expected_map := map[string]interface{}{"QUEUE": map[string]interface{}{
		qosSchedIntf + "|" + qosSchedQueueLoId: map[string]interface{}{
			"scheduler": qosSchedSp + "@1@BE1",
		}}}
	t.Run("Verify queue follows its input",
		verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|"+qosSchedQueueLoId, expected_map, false))

	expected_map = map[string]interface{}{"QUEUE": map[string]interface{}{
		qosSchedIntf + "|" + qosSchedQueueHiId: map[string]interface{}{
			"scheduler": qosSchedSp + "@0",
		}}}
	t.Run("Verify untouched sequence stays bound",
		verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|"+qosSchedQueueHiId, expected_map, false))

	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

////////////////////////////////////////////////////////////////////////////////
// Port shaper
////////////////////////////////////////////////////////////////////////////////

// qosSchedShapedPolicyJson is qosSchedFpPolicyJson with a two-rate-three-color
// rate on the weighted sequence, which caps its three queues together. With
// strictRate the strict sequence sets a rate as well.
func qosSchedShapedPolicyJson(name string, strictRate bool) string {
	strictType, strictRateJson := "", ""
	if strictRate {
		strictType = `,"type":"TWO_RATE_THREE_COLOR"`
		strictRateJson = `,"two-rate-three-color":{"config":{"cir":"100000000","pir":"200000000"}}`
	}
	return `{"openconfig-qos:scheduler-policy":[{
		"name":"` + name + `",
		"config":{"name":"` + name + `"},
		"schedulers":{"scheduler":[
		{
			"sequence":0,
			"config":{"sequence":0,"priority":"STRICT"` + strictType + `},
			"inputs":{"input":[
				{"id":"AF4","config":{"id":"AF4","input-type":"QUEUE","queue":"AF4","weight":"99"}},
				{"id":"NC1","config":{"id":"NC1","input-type":"QUEUE","queue":"NC1","weight":"100"}}]}` + strictRateJson + `
		},
		{
			"sequence":1,
			"config":{"sequence":1,"type":"TWO_RATE_THREE_COLOR"},
			"inputs":{"input":[
				{"id":"BE1","config":{"id":"BE1","input-type":"QUEUE","queue":"BE1","weight":"1"}},
				{"id":"BE0","config":{"id":"BE0","input-type":"QUEUE","queue":"BE0","weight":"2"}},
				{"id":"AF1","config":{"id":"AF1","input-type":"QUEUE","queue":"AF1","weight":"4"}}]},
			"two-rate-three-color":{"config":{"cir":"1000000000","pir":"2000000000","bc":10000,"be":20000}}
		}]}
	}]}`
}

// qosSchedPortShaper is the expected PORT_QOS_MAP row of an interface bound to
// the port shaper sched.
func qosSchedPortShaper(ifName string, sched string) map[string]interface{} {
	return map[string]interface{}{"PORT_QOS_MAP": map[string]interface{}{
		ifName: map[string]interface{}{"scheduler": sched}}}
}

// qosSchedPortUnshaped is the expected PORT_QOS_MAP row of an interface whose
// port shaper was its only field and was removed.
func qosSchedPortUnshaped(ifName string) map[string]interface{} {
	return map[string]interface{}{"PORT_QOS_MAP": map[string]interface{}{
		ifName: map[string]interface{}{"NULL": "NULL"}}}
}

// Test_qos_sched_port_shaper covers the rate of a sequence with several inputs,
// which OpenConfig applies to the inputs together. It has to become a port
// shaper rather than a copy of the rate on every queue, which would let each
// queue reach the full rate on its own. An interface bound to the policy takes
// the shaper, and one moved to a policy without one loses it.
func Test_qos_sched_port_shaper(t *testing.T) {
	defer qosSchedSetup()()

	qosSchedCreatePolicy(t, qosSchedSp2)

	t.Log("\n\n+++++++++++++ The rate of the sequence goes on a scheduler of its own ++++++++++++")
	t.Run("Create policy",
		processSetRequest(qosSchedPolicyUrl, qosSchedShapedPolicyJson(qosSchedSp, false), "PUT", false, nil))
	time.Sleep(1 * time.Second)

	expected_map := map[string]interface{}{"SCHEDULER": map[string]interface{}{
		qosSchedSp + "@1": map[string]interface{}{
			"type": "DWRR",
			"pir":  "250000000",
			"pbs":  "20000",
		}}}
	t.Run("Verify port shaper",
		verifyDbResult(rclient, "SCHEDULER|"+qosSchedSp+"@1", expected_map, false))

	expected_map = map[string]interface{}{"QOS_UMF_SCHEDULER": map[string]interface{}{
		qosSchedSp + "@1": map[string]interface{}{"cir": "125000000", "cbs": "10000"}}}
	t.Run("Verify committed rate kept off the port",
		verifyDbResult(rclient, "QOS_UMF_SCHEDULER|"+qosSchedSp+"@1", expected_map, false))

	expected_map = map[string]interface{}{"SCHEDULER": map[string]interface{}{
		qosSchedSp + "@1@BE0": map[string]interface{}{"type": "DWRR", "weight": "2"}}}
	t.Run("Verify input carries its weight alone",
		verifyDbResult(rclient, "SCHEDULER|"+qosSchedSp+"@1@BE0", expected_map, false))

	t.Run("Verify no shaper for a sequence without a rate",
		verifyDbResult(rclient, "SCHEDULER|"+qosSchedSp+"@0", map[string]interface{}{}, false))

	t.Log("\n\n+++++++++++++ Binding the policy binds the port shaper ++++++++++++")
	t.Run("Bind policy",
		processSetRequest(qosSchedEgressBindUrl(qosSchedIntf),
			`{"config":{"name":"`+qosSchedSp+`"}}`, "PATCH", false, nil))
	time.Sleep(1 * time.Second)

	t.Run("Verify port shaper bound",
		verifyDbResult(rclient, "PORT_QOS_MAP|"+qosSchedIntf, qosSchedPortShaper(qosSchedIntf, qosSchedSp+"@1"), false))

	expected_map = map[string]interface{}{"QUEUE": map[string]interface{}{
		qosSchedIntf + "|0": map[string]interface{}{"scheduler": qosSchedSp + "@1@BE1"}}}
	t.Run("Verify queue keeps its own scheduler",
		verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|0", expected_map, false))

	t.Log("\n\n+++++++++++++ Read back ++++++++++++")
	seqUrl := qosSchedPolicyUrl + "/scheduler-policy[name=" + qosSchedSp + "]/schedulers/scheduler[sequence=1]"
	t.Run("Get rate",
		processGetRequest(seqUrl+"/two-rate-three-color/config", nil,
			`{"openconfig-qos:config":{"bc":10000,"be":20000,"cir":"1000000000","pir":"2000000000"}}`, false))
	t.Run("Get sequence state",
		processGetRequest(seqUrl+"/state", nil,
			`{"openconfig-qos:state":{"sequence":1,"type":"openconfig-qos-types:TWO_RATE_THREE_COLOR"}}`, false))
	t.Run("Get input state",
		processGetRequest(qosSchedPolicyInputUrl(qosSchedSp, "1", "BE0")+"/state", nil,
			`{"openconfig-qos:state":{"id":"BE0","input-type":"QUEUE","queue":"BE0","weight":"2"}}`, false))

	t.Log("\n\n+++++++++++++ A policy without a shaper unbinds it ++++++++++++")
	t.Run("Rebind policy",
		processSetRequest(qosSchedEgressBindUrl(qosSchedIntf),
			`{"config":{"name":"`+qosSchedSp2+`"}}`, "PATCH", false, nil))
	time.Sleep(1 * time.Second)

	t.Run("Verify port shaper unbound",
		verifyDbResult(rclient, "PORT_QOS_MAP|"+qosSchedIntf, qosSchedPortUnshaped(qosSchedIntf), false))

	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

// Test_qos_sched_port_shaper_split_sequence covers a bound single input sequence
// with a rate gaining a second input. Its row becomes the port shaper of the
// sequence, its queue follows the input to a row of its own, and the bound
// interface takes the shaper. Unbinding the interface removes the shaper.
func Test_qos_sched_port_shaper_split_sequence(t *testing.T) {
	defer qosSchedSetup()()

	qosSchedCreatePolicy(t, qosSchedSp)
	t.Run("Bind policy",
		processSetRequest(qosSchedEgressBindUrl(qosSchedIntf),
			`{"config":{"name":"`+qosSchedSp+`"}}`, "PATCH", false, nil))
	time.Sleep(1 * time.Second)

	t.Log("\n\n+++++++++++++ Sequence 1 gains a second input ++++++++++++")
	url_body_json := `{"openconfig-qos:scheduler-policy":[{
		"name":"` + qosSchedSp + `",
		"config":{"name":"` + qosSchedSp + `"},
		"schedulers":{"scheduler":[
		{
			"sequence":0,
			"config":{"sequence":0,"priority":"STRICT"},
			"inputs":{"input":[{"id":"` + qosSchedQueueHi + `",
				"config":{"id":"` + qosSchedQueueHi + `","input-type":"QUEUE"}}]}
		},
		{
			"sequence":1,
			"config":{"sequence":1,"type":"TWO_RATE_THREE_COLOR"},
			"inputs":{"input":[
				{"id":"BE1","config":{"id":"BE1","input-type":"QUEUE","weight":"10"}},
				{"id":"BE0","config":{"id":"BE0","input-type":"QUEUE","weight":"20"}}]},
			"two-rate-three-color":{"config":{"cir":"1000000000","pir":"2000000000"}}
		}]}
	}]}`
	t.Run("Replace policy",
		processSetRequest(qosSchedPolicyUrl, url_body_json, "PUT", false, nil))
	time.Sleep(1 * time.Second)

	expected_map := map[string]interface{}{"SCHEDULER": map[string]interface{}{
		qosSchedSp + "@1": map[string]interface{}{
			"type": "DWRR",
			"pir":  "250000000",
		}}}
	t.Run("Verify row became the port shaper",
		verifyDbResult(rclient, "SCHEDULER|"+qosSchedSp+"@1", expected_map, false))
	expected_map = map[string]interface{}{"QOS_UMF_SCHEDULER": map[string]interface{}{
		qosSchedSp + "@1": map[string]interface{}{"cir": "125000000"}}}
	t.Run("Verify shaper records its committed rate and no input",
		verifyDbResult(rclient, "QOS_UMF_SCHEDULER|"+qosSchedSp+"@1", expected_map, false))

	expected_map = map[string]interface{}{"QUEUE": map[string]interface{}{
		qosSchedIntf + "|" + qosSchedQueueLoId: map[string]interface{}{
			"scheduler": qosSchedSp + "@1@BE1",
		}}}
	t.Run("Verify queue follows its input",
		verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|"+qosSchedQueueLoId, expected_map, false))

	t.Run("Verify bound interface takes the shaper",
		verifyDbResult(rclient, "PORT_QOS_MAP|"+qosSchedIntf, qosSchedPortShaper(qosSchedIntf, qosSchedSp+"@1"), false))

	t.Log("\n\n+++++++++++++ Unbinding removes the port shaper ++++++++++++")
	t.Run("Unbind policy", processDeleteRequest(qosSchedEgressBindUrl(qosSchedIntf), false))
	time.Sleep(1 * time.Second)

	t.Run("Verify port shaper unbound",
		verifyDbResult(rclient, "PORT_QOS_MAP|"+qosSchedIntf, qosSchedPortUnshaped(qosSchedIntf), false))

	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

// Test_qos_sched_port_shaper_one_per_policy covers two sequences with several
// inputs each setting a rate. An interface has a single port shaper, so the
// policy is refused rather than left to cap only one of them.
func Test_qos_sched_port_shaper_one_per_policy(t *testing.T) {
	defer qosSchedSetup()()

	expErr := tlerr.InvalidArgs("Scheduler policy %v: only one scheduler with several inputs may set a rate, as an interface has a single port shaper",
		qosSchedSp)
	t.Run("Create policy",
		processSetRequest(qosSchedPolicyUrl, qosSchedShapedPolicyJson(qosSchedSp, true), "PUT", true, expErr))

	for _, seq := range []string{"0", "1"} {
		t.Run("Verify no shaper "+seq,
			verifyDbResult(rclient, "SCHEDULER|"+qosSchedSp+"@"+seq, map[string]interface{}{}, false))
	}

	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

// qosSchedSharedRatePolicyJson is a policy whose one sequence caps the high and
// the low queue together.
func qosSchedSharedRatePolicyJson(name string) string {
	return `{"openconfig-qos:scheduler-policy":[{
		"name":"` + name + `",
		"config":{"name":"` + name + `"},
		"schedulers":{"scheduler":[{
			"sequence":0,
			"config":{"sequence":0,"type":"TWO_RATE_THREE_COLOR"},
			"inputs":{"input":[
				{"id":"` + qosSchedQueueHi + `","config":{"id":"` + qosSchedQueueHi + `","input-type":"QUEUE","queue":"` + qosSchedQueueHi + `"}},
				{"id":"` + qosSchedQueueLo + `","config":{"id":"` + qosSchedQueueLo + `","input-type":"QUEUE","queue":"` + qosSchedQueueLo + `"}}]},
			"two-rate-three-color":{"config":{"cir":"1000000000","pir":"2000000000","bc":100000,"be":100000}}
		}]}
	}]}`
}

// Test_qos_sched_keeps_queue_ids_given_earlier covers a client numbering its
// queues in one request and replacing a scheduler policy draining them in a
// later one, as featureprofiles does. Neither a policy with a sequence of
// several inputs, which leaves its queues to their default ids, nor one
// whose sequences would derive other ids renumbers them.
func Test_qos_sched_keeps_queue_ids_given_earlier(t *testing.T) {
	transformer.TestingQosClearState()
	defer transformer.TestingQosClearState()
	defer qosSchedSetup()()

	t.Log("\n\n+++++++++++++ An update numbers the queues ++++++++++++")
	t.Run("Number queues",
		processSetRequest("/openconfig-qos:qos/queues", `{"openconfig-qos:queues":{"queue":[
			{"name":"`+qosSchedQueueHi+`","config":{"name":"`+qosSchedQueueHi+`","queue-id":6}},
			{"name":"`+qosSchedQueueLo+`","config":{"name":"`+qosSchedQueueLo+`","queue-id":1}}]}}`, "PATCH", false, nil))
	time.Sleep(1 * time.Second)
	t.Run("Get queue id",
		processGetRequest("/openconfig-qos:qos/queues/queue[name="+qosSchedQueueLo+"]/config", nil,
			`{"openconfig-qos:config":{"name":"`+qosSchedQueueLo+`","queue-id":1}}`, false))

	t.Log("\n\n+++++++++++++ A shared rate policy keeps them ++++++++++++")
	t.Run("Replace policy "+qosSchedSp,
		processSetRequest(qosSchedPolicyUrl+"/scheduler-policy[name="+qosSchedSp+"]",
			qosSchedSharedRatePolicyJson(qosSchedSp), "PUT", false, nil))
	time.Sleep(1 * time.Second)
	t.Run("Bind policy "+qosSchedSp,
		processSetRequest(qosSchedEgressBindUrl(qosSchedIntf),
			`{"config":{"name":"`+qosSchedSp+`"}}`, "PATCH", false, nil))
	time.Sleep(1 * time.Second)
	for id, qid := range map[string]string{qosSchedQueueHi: "6", qosSchedQueueLo: "1"} {
		expected_map := map[string]interface{}{"QUEUE": map[string]interface{}{
			qosSchedIntf + "|" + qid: map[string]interface{}{"scheduler": qosSchedSp + "@0@" + id}}}
		t.Run("Verify "+id+" on queue "+qid,
			verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|"+qid, expected_map, false))
	}
	t.Run("Verify nothing on the default queue of "+qosSchedQueueLo,
		verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|0", map[string]interface{}{}, false))
	t.Run("Get queue id after the policy",
		processGetRequest("/openconfig-qos:qos/queues/queue[name="+qosSchedQueueLo+"]/config", nil,
			`{"openconfig-qos:config":{"name":"`+qosSchedQueueLo+`","queue-id":1}}`, false))

	t.Log("\n\n+++++++++++++ A policy deriving other ids keeps them ++++++++++++")
	t.Run("Replace policy "+qosSchedSp2,
		processSetRequest(qosSchedPolicyUrl+"/scheduler-policy[name="+qosSchedSp2+"]",
			qosSchedPolicyJson(qosSchedSp2), "PUT", false, nil))
	time.Sleep(1 * time.Second)
	t.Run("Bind policy "+qosSchedSp2,
		processSetRequest(qosSchedEgressBindUrl(qosSchedIntf2),
			`{"config":{"name":"`+qosSchedSp2+`"}}`, "PATCH", false, nil))
	time.Sleep(1 * time.Second)
	for seq, qid := range map[string]string{"0": "6", "1": "1"} {
		expected_map := map[string]interface{}{"QUEUE": map[string]interface{}{
			qosSchedIntf2 + "|" + qid: map[string]interface{}{"scheduler": qosSchedSp2 + "@" + seq}}}
		t.Run("Verify sequence "+seq+" on queue "+qid,
			verifyDbResult(rclient, "QUEUE|"+qosSchedIntf2+"|"+qid, expected_map, false))
	}

	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

// qosSchedOneInputPolicyJson is a policy with one weighted scheduler on queue 0,
// with the given weight and rate subtree.
func qosSchedOneInputPolicyJson(name, weight, rateJson string) string {
	return `{"openconfig-qos:scheduler-policy":[{
		"name":"` + name + `",
		"config":{"name":"` + name + `"},
		"schedulers":{"scheduler":[{
			"sequence":1,
			"config":{"sequence":1,"type":"TWO_RATE_THREE_COLOR"},
			"inputs":{"input":[{"id":"` + qosSchedQueueLo + `",
				"config":{"id":"` + qosSchedQueueLo + `","input-type":"QUEUE","weight":"` + weight + `"}}]},
			"two-rate-three-color":{"config":` + rateJson + `}
		}]}
	}]}`
}

// Test_qos_sched_rejects_what_config_reload_refuses covers the weights and
// burst sizes the sonic-scheduler model refuses, which would otherwise be
// written and then fail config reload once saved.
func Test_qos_sched_rejects_what_config_reload_refuses(t *testing.T) {
	defer qosSchedSetup()()

	rates := `{"cir":"400000000","pir":"800000000"}`
	tests := []struct {
		name    string
		weight  string
		rate    string
		wantErr error
	}{
		{"weight 0", "0", rates, tlerr.InvalidArgs("Scheduler policy %v sequence %v input %v: weight %v is out of range 1..100",
			qosSchedSp, "1", qosSchedQueueLo, "0")},
		{"weight 101", "101", rates, tlerr.InvalidArgs("Scheduler policy %v sequence %v input %v: weight %v is out of range 1..100",
			qosSchedSp, "1", qosSchedQueueLo, "101")},
		{"bc without cir", "10", `{"pir":"800000000","bc":10000}`,
			tlerr.InvalidArgs("Scheduler policy %v: the committed burst size needs a committed rate", qosSchedSp)},
		{"be without pir", "10", `{"cir":"400000000","bc":10000,"be":20000}`,
			tlerr.InvalidArgs("Scheduler policy %v: the excess burst size needs a peak rate", qosSchedSp)},
		{"be below bc", "10", `{"cir":"400000000","pir":"800000000","bc":20000,"be":10000}`,
			tlerr.InvalidArgs("Scheduler policy %v: the excess burst size %v is below the committed burst size %v",
				qosSchedSp, uint64(10000), uint64(20000))},
	}
	for _, tc := range tests {
		t.Run(tc.name, processSetRequest(qosSchedPolicyUrl,
			qosSchedOneInputPolicyJson(qosSchedSp, tc.weight, tc.rate), "PUT", true, tc.wantErr))
		t.Run("Verify no scheduler after "+tc.name,
			verifyDbResult(rclient, "SCHEDULER|"+qosSchedSp+"@1", map[string]interface{}{}, false))
	}

	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

// Test_qos_replace_empties_bound_policy covers a replace of /qos that keeps a
// bound interface but no longer gives its policy any scheduler, as a test
// starting over on a box configured by an earlier run does. The schedulers go,
// so the queues naming them have to be unbound in the same request.
func Test_qos_replace_empties_bound_policy(t *testing.T) {
	defer qosSchedSetup()()

	qosSchedCreatePolicy(t, qosSchedSp)
	t.Run("Bind policy",
		processSetRequest(qosSchedEgressBindUrl(qosSchedIntf),
			`{"config":{"name":"`+qosSchedSp+`"}}`, "PATCH", false, nil))
	time.Sleep(1 * time.Second)

	t.Log("\n\n+++++++++++++ Replace /qos with the policy emptied ++++++++++++")
	url_body_json := `{"openconfig-qos:qos":{
		"interfaces":{"interface":[{"interface-id":"` + qosSchedIntf + `",
			"config":{"interface-id":"` + qosSchedIntf + `"}}]},
		"scheduler-policies":{"scheduler-policy":[{"name":"` + qosSchedSp + `",
			"config":{"name":"` + qosSchedSp + `"}}]}}}`
	t.Run("Replace qos",
		processSetRequest("/openconfig-qos:qos", url_body_json, "PUT", false, nil))
	time.Sleep(1 * time.Second)

	for _, seq := range []string{"0", "1"} {
		t.Run("Verify scheduler "+seq+" removed",
			verifyDbResult(rclient, "SCHEDULER|"+qosSchedSp+"@"+seq, map[string]interface{}{}, false))
	}
	for _, qid := range []string{qosSchedQueueHiId, qosSchedQueueLoId} {
		t.Run("Verify queue "+qid+" unbound",
			verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|"+qid, qosSchedUnboundQueue(), false))
	}

	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

// Test_qos_intf_ref covers the interface-ref of a QoS interface. SONiC applies
// QoS to the port itself, so only a reference to that same port is accepted.
func Test_qos_intf_ref(t *testing.T) {
	intfJson := func(ref string) string {
		return `{"openconfig-qos:interfaces":{"interface":[{
			"interface-id":"` + qosSchedIntf + `",
			"config":{"interface-id":"` + qosSchedIntf + `"},
			"interface-ref":{"config":{"interface":"` + ref + `"}}
		}]}}`
	}

	t.Log("\n\n+++++++++++++ A reference to the interface itself is accepted ++++++++++++")
	t.Run("Reference self",
		processSetRequest("/openconfig-qos:qos/interfaces", intfJson(qosSchedIntf), "PATCH", false, nil))
	t.Run("Get reference config",
		processGetRequest("/openconfig-qos:qos/interfaces/interface[interface-id="+qosSchedIntf+"]/interface-ref/config",
			nil, `{"openconfig-qos:config":{"interface":"`+qosSchedIntf+`"}}`, false))

	t.Log("\n\n+++++++++++++ A reference to another interface is refused ++++++++++++")
	var expErr error = tlerr.NotSupported("QoS interface %v: interface-ref must name %v, not %v",
		qosSchedIntf, qosSchedIntf, qosSchedIntf2)
	t.Run("Reference other",
		processSetRequest("/openconfig-qos:qos/interfaces", intfJson(qosSchedIntf2), "PATCH", true, expErr))

	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}

////////////////////////////////////////////////////////////////////////////////
// Guards
////////////////////////////////////////////////////////////////////////////////

// Test_qos_sched_egress_bind_unknown_policy covers naming a policy that does not
// exist. Accepting it would leave the interface silently unscheduled.
func Test_qos_sched_egress_bind_unknown_policy(t *testing.T) {
	defer qosSchedSetup()()

	t.Log("\n\n+++++++++++++ Binding an unknown policy is refused ++++++++++++")
	expErr := tlerr.NotFoundError{Format: "Scheduler policy NO_SUCH_POLICY not found"}
	t.Run("Bind unknown policy",
		processSetRequest(qosSchedEgressBindUrl(qosSchedIntf),
			`{"config":{"name":"NO_SUCH_POLICY"}}`, "PATCH", true, expErr))

	empty := map[string]interface{}{}
	t.Run("Verify nothing bound",
		verifyDbResult(rclient, "QUEUE|"+qosSchedIntf+"|"+qosSchedQueueHiId, empty, false))

	t.Log("\n\n+++++++++++++ Done ++++++++++++")
}
