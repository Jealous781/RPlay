#ifndef RPLAY_CHIAKI_BRIDGE_H
#define RPLAY_CHIAKI_BRIDGE_H

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#include <chiaki/audio.h>
#include <chiaki/audioreceiver.h>
#include <chiaki/common.h>
#include <chiaki/controller.h>
#include <chiaki/discovery.h>
#include <chiaki/discoveryservice.h>
#include <chiaki/log.h>
#include <chiaki/opusencoder.h>
#include <chiaki/regist.h>
#include <chiaki/session.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct rplay_discovered_host_t {
	char *host_addr;
	char *host_name;
	char *host_id;
	char *system_version;
	char *host_type;
	bool is_ps5;
	int state; // 0 = unknown, 1 = ready, 2 = standby
} RPlayDiscoveredHost;

typedef struct rplay_discovery_t RPlayDiscovery;

typedef struct rplay_regist_result_t {
	int status; // 0 = success, 1 = canceled, -1 = failed
	bool is_ps5;
	uint8_t server_mac[6];
	char server_nickname[0x20];
	char rp_regist_key[CHIAKI_SESSION_AUTH_SIZE];
	uint8_t rp_key[0x10];
} RPlayRegistResult;

typedef struct rplay_regist_t RPlayRegist;

typedef struct rplay_session_config_t {
	bool ps5;
	const char *host;
	const char *regist_key;
	size_t regist_key_len;
	const uint8_t *morning;
	int resolution_preset;
	int fps_preset;
	unsigned int bitrate;
	int codec;
	bool enable_dualsense;
	bool enable_keyboard;
	bool adaptive_resolutions;
} RPlaySessionConfig;

typedef struct rplay_session_t RPlaySession;

// Console → server stream statistics, read from libchiaki's own counters.
typedef struct rplay_stream_stats_t {
	double bitrate_mbps;       // measured video bitrate
	double packet_loss;        // 0..1, as reported to the console
	uint64_t frames_lost;      // unrecoverable video frames since session start
	uint64_t frames_recovered; // video frames rebuilt by FEC
	uint64_t rtt_us;
} RPlayStreamStats;

ChiakiErrorCode rplay_chiaki_global_init(void);
// Selects which libchiaki log categories are printed (CHIAKI_LOG_* flags).
void rplay_set_log_mask(int mask);

// extra_hosts_csv is an optional comma-separated list of IPv4 addresses or host
// names to probe directly in addition to every local broadcast address.
RPlayDiscovery *rplay_discovery_start(const char *extra_hosts_csv, ChiakiErrorCode *err_out);
void rplay_discovery_finish(RPlayDiscovery *d, RPlayDiscoveredHost **hosts_out, size_t *count_out);
void rplay_discovery_free_hosts(RPlayDiscoveredHost *hosts, size_t count);

ChiakiErrorCode rplay_wakeup(const char *host, uint64_t user_credential, bool ps5);

RPlayRegist *rplay_regist_start(ChiakiTarget target, const char *host, const uint8_t *psn_account_id, uint32_t pin, ChiakiErrorCode *err_out);
void rplay_regist_cancel(RPlayRegist *r);
void rplay_regist_wait(RPlayRegist *r, RPlayRegistResult *out);
void rplay_regist_fini(RPlayRegist *r);

RPlaySession *rplay_session_start(uintptr_t handle, const RPlaySessionConfig *cfg, ChiakiErrorCode *err_out);
ChiakiErrorCode rplay_session_set_controller_state(RPlaySession *s, const ChiakiControllerState *state);
ChiakiErrorCode rplay_session_toggle_mic(RPlaySession *s, bool muted);
ChiakiErrorCode rplay_session_send_mic_pcm(RPlaySession *s, const uint8_t *mono_pcm_le, size_t byte_len);
ChiakiErrorCode rplay_session_request_keyframe(RPlaySession *s);
void rplay_session_set_client_congestion(RPlaySession *s, double loss);
ChiakiErrorCode rplay_session_goto_sleep(RPlaySession *s);
ChiakiErrorCode rplay_session_set_login_pin(RPlaySession *s, const char *pin);
ChiakiErrorCode rplay_session_keyboard_set_text(RPlaySession *s, const char *text);
ChiakiErrorCode rplay_session_keyboard_accept(RPlaySession *s);
ChiakiErrorCode rplay_session_keyboard_reject(RPlaySession *s);
void rplay_session_get_stats(RPlaySession *s, RPlayStreamStats *out);
void rplay_session_stop_and_free(RPlaySession *s);

#ifdef __cplusplus
}
#endif

#endif // RPLAY_CHIAKI_BRIDGE_H
