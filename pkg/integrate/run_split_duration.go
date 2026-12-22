// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import "time"

// recordCheckDuration stores the Check call that this run actually made.
// A zero duration stays recorded, so a finished call is distinct from one
// that never started.
func (r *RunReport) recordCheckDuration(d time.Duration) {
	if r == nil {
		return
	}
	r.CheckDuration = d
	r.checkDurationMeasured = true
}

// recordReclaimDuration stores the finishRunReclaim call that this run
// actually made. An earlier return, including a refused local fast-forward,
// leaves the flag false.
func (r *RunReport) recordReclaimDuration(d time.Duration) {
	if r == nil {
		return
	}
	r.ReclaimDuration = d
	r.reclaimDurationMeasured = true
}

// measuredDurationMS omits a call that did not run. A finished call of zero
// milliseconds is 0. The caller does not add the result to another clock.
func measuredDurationMS(measured bool, d time.Duration) *int {
	if !measured {
		return nil
	}
	ms := int(d.Milliseconds())
	return &ms
}
