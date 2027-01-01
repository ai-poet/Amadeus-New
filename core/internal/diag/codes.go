package diag

// Even a well-formed token could be an app identifier or a secret. Keep the
// vocabulary closed for both producers and data read back from disk.
func safePhase(v string) string {
	switch v {
	case "boot", "bridge", "bubble", "call", "file", "http", "legacy", "mcp", "omni", "overlay",
		"permission", "proxy", "reminder", "screen", "session", "video", "webview", "widget",
		"ws":
		return v
	}
	return "unknown"
}

func safeReason(v string) string {
	switch v {
	case "ack_retry_failed", "ack_timeout_retry", "audio_started", "audio_window", "backup_failed",
		"cancel_pending", "cancel_retried", "cancel_timeout", "cancelled", "closed",
		"cloud_override", "commentary_failed", "commentary_fallback", "config_cleanup_failed",
		"config_read_failed", "config_reset", "connect_retry", "connected", "debug",
		"delete_error_ignored", "desktop_libs_missing", "detection_restored", "dns_ready",
		"drop_invalid", "dry_run_ignored", "ended", "error", "frame_decode_failed", "frame_sent",
		"frame_too_large", "history_save_failed", "idle_closed", "image_committed",
		"image_converted", "image_kept", "info", "instructions_restore_failed",
		"instructions_update_failed", "invalid_cloud_override", "invalid_config",
		"invalid_flags", "invalid_json", "invalid_prefix_padding_ms",
		"invalid_silence_duration_ms", "invalid_threshold", "item_delete_failed", "item_deleted",
		"load_failed", "manual_mode", "mcp_init_failed", "mcp_list_failed", "mcp_ready",
		"mcp_refresh_failed", "mcp_update_failed", "notify_failed", "notify_refused",
		"origin_denied", "panic", "peer_initialized", "permission_denied", "persist_failed",
		"policy_changed", "port_busy", "probe_failed", "rebuilt", "recovery_page", "resume_after_crash", "provider_init_failed", "recovery_exhausted",
		"rejected_cancelled", "reload_pending", "renderer_ended", "response_created",
		"response_done", "response_rejected", "reverse_request_dropped",
		"screen_fallback_ignored", "server_error", "settings_read_failed", "shutdown_failed",
		"speech_started", "startup_failed", "state_invalid", "state_load_failed", "stop_ignored",
		"summary_failed", "timeout", "tool_alignment_failed", "tool_failed", "tool_image_failed",
		"tool_interrupted", "tool_name_collision", "translation_failed", "tts_flush_failed",
		"ui_ready", "unauthenticated_all_interfaces", "unauthenticated_non_loopback",
		"unavailable", "update_failed", "updated", "upstream_error", "vad_after_cancel",
		"vad_after_response", "vad_after_tool", "vad_deferred", "vad_merged", "vad_retry",
		"vad_scheduled", "vad_sent", "warn", "write_queue_full":
		return v
	}
	return "unknown"
}
