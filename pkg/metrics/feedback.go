package metrics

// Reservation and notification feedback metrics are registered through these
// helpers so the metric-name contract is visible to the repository's metric
// scanner and documentation tests.
func AddReservationHold(r *Registry, outcome string, n int) {
	if r != nil && n > 0 {
		r.Add("reservation_hold_total", Labels{"outcome": outcome}, float64(n))
	}
}

func AddReservationEvent(r *Registry, kind string, n int) {
	if r != nil && n > 0 {
		r.Add("reservation_events_total", Labels{"kind": kind}, float64(n))
	}
}

func AddNotificationDelivery(r *Registry, outcome string, n int) {
	if r != nil && n > 0 {
		r.Add("notification_delivery_total", Labels{"outcome": outcome}, float64(n))
	}
}

func AddReservationControllerError(r *Registry, operation string, n int) {
	if r != nil && n > 0 {
		r.Add("reservation_controller_errors_total", Labels{"operation": operation}, float64(n))
	}
}

func AddReservationControllerReconcile(r *Registry, outcome string, n int) {
	if r != nil && n > 0 {
		r.Add("reservation_controller_reconcile_total", Labels{"outcome": outcome}, float64(n))
	}
}

func AddReservationLeaseTerminal(r *Registry, state string, n int) {
	if r != nil && n > 0 {
		r.Add("reservation_lease_terminal_total", Labels{"state": state}, float64(n))
	}
}

func AddReservationReminder(r *Registry, outcome string, n int) {
	if r != nil && n > 0 {
		r.Add("reservation_reminders_total", Labels{"outcome": outcome}, float64(n))
	}
}

func AddReservationActivation(r *Registry, outcome string, n int) {
	if r != nil && n > 0 {
		r.Add("reservation_activation_total", Labels{"outcome": outcome}, float64(n))
	}
}

func SetReservationQueueRequests(r *Registry, value float64) {
	if r != nil {
		r.Set("reservation_queue_requests", nil, value)
	}
}

func SetReservationMaxWaitMillis(r *Registry, value float64) {
	if r != nil {
		r.Set("reservation_queue_max_wait_millis", nil, value)
	}
}

func SetReservationMaxIdleGapMillis(r *Registry, value float64) {
	if r != nil {
		r.Set("reservation_queue_max_idle_gap_millis", nil, value)
	}
}

func ReplaceReservationBookings(r *Registry, series []Series) {
	if r != nil {
		r.ReplaceGauge("reservation_bookings", series)
	}
}

func ReplaceNotificationOutbox(r *Registry, series []Series) {
	if r != nil {
		r.ReplaceGauge("notification_outbox_messages", series)
	}
}
