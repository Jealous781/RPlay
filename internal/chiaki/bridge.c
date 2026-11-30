//go:build chiaki

#include "bridge.h"
#include "_cgo_export.h"

#include <arpa/inet.h>
#include <ifaddrs.h>
#include <net/if.h>
#include <netdb.h>
#include <netinet/in.h>
#include <pthread.h>
#include <stdatomic.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <time.h>

// Categories libchiaki prints, set once at startup by rplay_set_log_mask.
static atomic_int rplay_log_mask = CHIAKI_LOG_ERROR | CHIAKI_LOG_WARNING | CHIAKI_LOG_INFO;

void rplay_set_log_mask(int mask)
{
	atomic_store(&rplay_log_mask, mask & CHIAKI_LOG_ALL);
}

static void rplay_init_log(ChiakiLog *log)
{
	chiaki_log_init(log, (uint32_t)atomic_load(&rplay_log_mask), chiaki_log_cb_print, NULL);
}

static char *rplay_strdup_or_empty(const char *s)
{
	if (!s)
		return strdup("");
	return strdup(s);
}

ChiakiErrorCode rplay_chiaki_global_init(void)
{
	return chiaki_lib_init();
}

/* ---------- Discovery ---------- */

struct rplay_discovery_t {
	ChiakiLog log;
	ChiakiDiscoveryService service;
	pthread_mutex_t mutex;
	RPlayDiscoveredHost *hosts;
	size_t hosts_count;
};

static void rplay_free_host_fields(RPlayDiscoveredHost *h)
{
	free(h->host_addr);
	free(h->host_name);
	free(h->host_id);
	free(h->system_version);
	free(h->host_type);
}

void rplay_discovery_free_hosts(RPlayDiscoveredHost *hosts, size_t count)
{
	if (!hosts)
		return;
	for (size_t i = 0; i < count; i++)
		rplay_free_host_fields(&hosts[i]);
	free(hosts);
}

static void rplay_discovery_cb(ChiakiDiscoveryHost *hosts, size_t hosts_count, void *user)
{
	RPlayDiscovery *d = (RPlayDiscovery *)user;
	RPlayDiscoveredHost *copy = NULL;

	if (hosts_count > 0)
	{
		copy = (RPlayDiscoveredHost *)calloc(hosts_count, sizeof(RPlayDiscoveredHost));
		if (!copy)
			return;

		for (size_t i = 0; i < hosts_count; i++)
		{
			ChiakiDiscoveryHost *src = &hosts[i];
			RPlayDiscoveredHost *dst = &copy[i];
			dst->host_addr = rplay_strdup_or_empty(src->host_addr);
			dst->host_name = rplay_strdup_or_empty(src->host_name);
			dst->host_id = rplay_strdup_or_empty(src->host_id);
			dst->system_version = rplay_strdup_or_empty(src->system_version);
			dst->host_type = rplay_strdup_or_empty(src->host_type);
			dst->is_ps5 = chiaki_discovery_host_is_ps5(src);
			switch (src->state)
			{
				case CHIAKI_DISCOVERY_HOST_STATE_READY:
					dst->state = 1;
					break;
				case CHIAKI_DISCOVERY_HOST_STATE_STANDBY:
					dst->state = 2;
					break;
				default:
					dst->state = 0;
					break;
			}
		}
	}

	pthread_mutex_lock(&d->mutex);
	rplay_discovery_free_hosts(d->hosts, d->hosts_count);
	d->hosts = copy;
	d->hosts_count = hosts_count;
	pthread_mutex_unlock(&d->mutex);
}

static void rplay_collect_broadcast_addrs(struct sockaddr_storage **addrs_out, size_t *count_out)
{
	*addrs_out = NULL;
	*count_out = 0;

	struct ifaddrs *ifaddr = NULL;
	if (getifaddrs(&ifaddr) != 0)
		return;

	size_t cap = 8;
	size_t count = 0;
	struct sockaddr_storage *addrs = (struct sockaddr_storage *)calloc(cap, sizeof(struct sockaddr_storage));
	if (!addrs)
	{
		freeifaddrs(ifaddr);
		return;
	}

	for (struct ifaddrs *ifa = ifaddr; ifa != NULL; ifa = ifa->ifa_next)
	{
		if (!ifa->ifa_addr || !ifa->ifa_broadaddr)
			continue;
		if ((ifa->ifa_flags & (IFF_UP | IFF_RUNNING | IFF_LOOPBACK | IFF_BROADCAST)) != (IFF_UP | IFF_RUNNING | IFF_BROADCAST))
			continue;
		if (ifa->ifa_addr->sa_family != AF_INET || ifa->ifa_broadaddr->sa_family != AF_INET)
			continue;

		struct sockaddr_in *bcast = (struct sockaddr_in *)ifa->ifa_broadaddr;
		if (bcast->sin_addr.s_addr == 0 || bcast->sin_addr.s_addr == htonl(INADDR_BROADCAST))
			continue;

		bool dup = false;
		for (size_t i = 0; i < count; i++)
		{
			struct sockaddr_in *existing = (struct sockaddr_in *)&addrs[i];
			if (existing->sin_addr.s_addr == bcast->sin_addr.s_addr)
			{
				dup = true;
				break;
			}
		}
		if (dup)
			continue;

		if (count == cap)
		{
			size_t new_cap = cap * 2;
			struct sockaddr_storage *grown = (struct sockaddr_storage *)realloc(addrs, new_cap * sizeof(struct sockaddr_storage));
			if (!grown)
				break;
			addrs = grown;
			cap = new_cap;
		}

		memset(&addrs[count], 0, sizeof(struct sockaddr_storage));
		struct sockaddr_in *dst = (struct sockaddr_in *)&addrs[count];
		dst->sin_family = AF_INET;
		dst->sin_addr = bcast->sin_addr;
		count++;
	}

	freeifaddrs(ifaddr);
	if (count == 0)
	{
		free(addrs);
		return;
	}
	*addrs_out = addrs;
	*count_out = count;
}

// Appends one sockaddr_in per host in a comma-separated list. The discovery
// service pings every entry of this list on both console ports, so adding a
// console's own address reaches it where broadcasts do not (other subnets,
// container networks).
static void rplay_append_unicast_hosts(struct sockaddr_storage **addrs_io, size_t *count_io, const char *hosts_csv)
{
	if (!hosts_csv || hosts_csv[0] == '\0')
		return;

	char *copy = strdup(hosts_csv);
	if (!copy)
		return;

	char *save = NULL;
	for (char *tok = strtok_r(copy, ",", &save); tok != NULL; tok = strtok_r(NULL, ",", &save))
	{
		while (*tok == ' ' || *tok == '\t')
			tok++;
		size_t len = strlen(tok);
		while (len > 0 && (tok[len - 1] == ' ' || tok[len - 1] == '\t'))
			tok[--len] = '\0';
		if (len == 0)
			continue;

		struct addrinfo hints;
		memset(&hints, 0, sizeof(hints));
		hints.ai_family = AF_INET;
		hints.ai_socktype = SOCK_DGRAM;
		struct addrinfo *res = NULL;
		if (getaddrinfo(tok, NULL, &hints, &res) != 0 || !res)
			continue;

		struct in_addr resolved = ((struct sockaddr_in *)res->ai_addr)->sin_addr;
		freeaddrinfo(res);

		bool dup = false;
		for (size_t i = 0; i < *count_io; i++)
		{
			if (((struct sockaddr_in *)&(*addrs_io)[i])->sin_addr.s_addr == resolved.s_addr)
			{
				dup = true;
				break;
			}
		}
		if (dup)
			continue;

		struct sockaddr_storage *grown = (struct sockaddr_storage *)realloc(*addrs_io, (*count_io + 1) * sizeof(struct sockaddr_storage));
		if (!grown)
			break;
		*addrs_io = grown;
		memset(&grown[*count_io], 0, sizeof(struct sockaddr_storage));
		struct sockaddr_in *dst = (struct sockaddr_in *)&grown[*count_io];
		dst->sin_family = AF_INET;
		dst->sin_addr = resolved;
		(*count_io)++;
	}

	free(copy);
}

RPlayDiscovery *rplay_discovery_start(const char *extra_hosts_csv, ChiakiErrorCode *err_out)
{
	RPlayDiscovery *d = (RPlayDiscovery *)calloc(1, sizeof(RPlayDiscovery));
	if (!d)
	{
		if (err_out)
			*err_out = CHIAKI_ERR_MEMORY;
		return NULL;
	}

	rplay_init_log(&d->log);
	if (pthread_mutex_init(&d->mutex, NULL) != 0)
	{
		free(d);
		if (err_out)
			*err_out = CHIAKI_ERR_THREAD;
		return NULL;
	}

	struct sockaddr_storage send_addr;
	memset(&send_addr, 0, sizeof(send_addr));
	struct sockaddr_in *in_addr = (struct sockaddr_in *)&send_addr;
	in_addr->sin_family = AF_INET;
	in_addr->sin_addr.s_addr = htonl(INADDR_BROADCAST);

	struct sockaddr_storage *bcast_addrs = NULL;
	size_t bcast_num = 0;
	rplay_collect_broadcast_addrs(&bcast_addrs, &bcast_num);
	rplay_append_unicast_hosts(&bcast_addrs, &bcast_num, extra_hosts_csv);

	ChiakiDiscoveryServiceOptions options;
	memset(&options, 0, sizeof(options));
	options.hosts_max = 32;
	options.host_drop_pings = 10;
	options.ping_ms = 250;
	options.ping_initial_ms = 0;
	options.send_addr = &send_addr;
	options.send_addr_size = sizeof(struct sockaddr_in);
	options.broadcast_addrs = bcast_addrs;
	options.broadcast_num = bcast_num;
	options.send_host = NULL;
	options.cb = rplay_discovery_cb;
	options.cb_user = d;

	ChiakiErrorCode err = chiaki_discovery_service_init(&d->service, &options, &d->log);
	free(bcast_addrs);

	if (err != CHIAKI_ERR_SUCCESS)
	{
		pthread_mutex_destroy(&d->mutex);
		free(d);
		if (err_out)
			*err_out = err;
		return NULL;
	}

	if (err_out)
		*err_out = CHIAKI_ERR_SUCCESS;
	return d;
}

void rplay_discovery_finish(RPlayDiscovery *d, RPlayDiscoveredHost **hosts_out, size_t *count_out)
{
	if (!d)
	{
		if (hosts_out)
			*hosts_out = NULL;
		if (count_out)
			*count_out = 0;
		return;
	}

	chiaki_discovery_service_fini(&d->service);

	pthread_mutex_lock(&d->mutex);
	if (hosts_out)
		*hosts_out = d->hosts;
	else
		rplay_discovery_free_hosts(d->hosts, d->hosts_count);
	if (count_out)
		*count_out = d->hosts_count;
	d->hosts = NULL;
	d->hosts_count = 0;
	pthread_mutex_unlock(&d->mutex);

	pthread_mutex_destroy(&d->mutex);
	free(d);
}

/* ---------- Wakeup ---------- */

ChiakiErrorCode rplay_wakeup(const char *host, uint64_t user_credential, bool ps5)
{
	ChiakiLog log;
	rplay_init_log(&log);
	return chiaki_discovery_wakeup(&log, NULL, host, user_credential, ps5);
}

/* ---------- Registration ---------- */

struct rplay_regist_t {
	ChiakiLog log;
	ChiakiRegist regist;
	pthread_mutex_t mutex;
	pthread_cond_t cond;
	bool done;
	RPlayRegistResult result;
};

static void rplay_regist_cb(ChiakiRegistEvent *event, void *user)
{
	RPlayRegist *r = (RPlayRegist *)user;

	pthread_mutex_lock(&r->mutex);
	memset(&r->result, 0, sizeof(r->result));
	switch (event->type)
	{
		case CHIAKI_REGIST_EVENT_TYPE_FINISHED_SUCCESS:
			r->result.status = 0;
			if (event->registered_host)
			{
				r->result.is_ps5 = chiaki_target_is_ps5(event->registered_host->target);
				memcpy(r->result.server_mac, event->registered_host->server_mac, sizeof(r->result.server_mac));
				memcpy(r->result.server_nickname, event->registered_host->server_nickname, sizeof(r->result.server_nickname));
				memcpy(r->result.rp_regist_key, event->registered_host->rp_regist_key, sizeof(r->result.rp_regist_key));
				memcpy(r->result.rp_key, event->registered_host->rp_key, sizeof(r->result.rp_key));
			}
			break;
		case CHIAKI_REGIST_EVENT_TYPE_FINISHED_CANCELED:
			r->result.status = 1;
			break;
		default:
			r->result.status = -1;
			break;
	}
	r->done = true;
	pthread_cond_broadcast(&r->cond);
	pthread_mutex_unlock(&r->mutex);
}

RPlayRegist *rplay_regist_start(ChiakiTarget target, const char *host, const uint8_t *psn_account_id, uint32_t pin, ChiakiErrorCode *err_out)
{
	RPlayRegist *r = (RPlayRegist *)calloc(1, sizeof(RPlayRegist));
	if (!r)
	{
		if (err_out)
			*err_out = CHIAKI_ERR_MEMORY;
		return NULL;
	}

	rplay_init_log(&r->log);
	if (pthread_mutex_init(&r->mutex, NULL) != 0)
	{
		free(r);
		if (err_out)
			*err_out = CHIAKI_ERR_THREAD;
		return NULL;
	}
	if (pthread_cond_init(&r->cond, NULL) != 0)
	{
		pthread_mutex_destroy(&r->mutex);
		free(r);
		if (err_out)
			*err_out = CHIAKI_ERR_THREAD;
		return NULL;
	}

	ChiakiRegistInfo info;
	memset(&info, 0, sizeof(info));
	info.target = target;
	info.host = host;
	info.broadcast = false;
	info.psn_online_id = NULL;
	memcpy(info.psn_account_id, psn_account_id, CHIAKI_PSN_ACCOUNT_ID_SIZE);
	info.pin = pin;
	info.console_pin = 0;
	info.holepunch_info = NULL;
	info.rudp = NULL;

	ChiakiErrorCode err = chiaki_regist_start(&r->regist, &r->log, &info, rplay_regist_cb, r);
	if (err != CHIAKI_ERR_SUCCESS)
	{
		pthread_cond_destroy(&r->cond);
		pthread_mutex_destroy(&r->mutex);
		free(r);
		if (err_out)
			*err_out = err;
		return NULL;
	}

	if (err_out)
		*err_out = CHIAKI_ERR_SUCCESS;
	return r;
}

void rplay_regist_cancel(RPlayRegist *r)
{
	if (!r)
		return;
	chiaki_regist_stop(&r->regist);
}

void rplay_regist_wait(RPlayRegist *r, RPlayRegistResult *out)
{
	if (!r)
		return;
	pthread_mutex_lock(&r->mutex);
	while (!r->done)
		pthread_cond_wait(&r->cond, &r->mutex);
	if (out)
		*out = r->result;
	pthread_mutex_unlock(&r->mutex);
}

void rplay_regist_fini(RPlayRegist *r)
{
	if (!r)
		return;
	chiaki_regist_fini(&r->regist);
	pthread_cond_destroy(&r->cond);
	pthread_mutex_destroy(&r->mutex);
	free(r);
}

/* ---------- Session ---------- */

struct rplay_session_t {
	ChiakiLog log;
	ChiakiSession session;
	uintptr_t handle;
	atomic_int audio_channels;
	atomic_int audio_rate;
	atomic_uint_fast64_t frames_lost;
	atomic_uint_fast64_t frames_recovered;
	uint64_t last_haptics_ms;
	bool haptics_was_active;
	pthread_mutex_t mic_mutex;
	bool mic_connected;
	bool mic_muted;
	bool mic_encoder_ready;
	ChiakiOpusEncoder opus_encoder;
};

static uint64_t rplay_monotonic_ms(void)
{
	struct timespec ts;
	clock_gettime(CLOCK_MONOTONIC, &ts);
	return (uint64_t)ts.tv_sec * 1000ULL + (uint64_t)(ts.tv_nsec / 1000000L);
}

static void rplay_haptics_frame_cb(uint8_t *buf, size_t buf_size, void *user)
{
	RPlaySession *s = (RPlaySession *)user;
	if (!s || !buf || buf_size < 4)
		return;

	size_t frames = buf_size / 4;
	uint64_t sum_l = 0;
	uint64_t sum_r = 0;
	for (size_t i = 0; i < frames; i++)
	{
		int16_t sl = 0;
		int16_t sr = 0;
		memcpy(&sl, buf + i * 4, sizeof(int16_t));
		memcpy(&sr, buf + i * 4 + 2, sizeof(int16_t));
		sum_l += (uint32_t)(sl < 0 ? -((int32_t)sl) : (int32_t)sl);
		sum_r += (uint32_t)(sr < 0 ? -((int32_t)sr) : (int32_t)sr);
	}

	uint32_t avg_l = (uint32_t)((sum_l * 2ULL) / frames);
	uint32_t avg_r = (uint32_t)((sum_r * 2ULL) / frames);
	if (avg_l <= 100)
		avg_l = 0;
	if (avg_r <= 100)
		avg_r = 0;

	uint32_t u8_l = (avg_l * 3U) >> 9;
	uint32_t u8_r = (avg_r * 3U) >> 9;
	if (u8_l > 255)
		u8_l = 255;
	if (u8_r > 255)
		u8_r = 255;

	if (u8_l == 0 && u8_r == 0)
	{
		if (s->haptics_was_active)
		{
			s->haptics_was_active = false;
			s->last_haptics_ms = rplay_monotonic_ms();
			goOnRumble(s->handle, 0, 0);
		}
		return;
	}

	uint64_t now_ms = rplay_monotonic_ms();
	bool first_burst = !s->haptics_was_active;
	s->haptics_was_active = true;
	if (first_burst || now_ms - s->last_haptics_ms >= 35ULL)
	{
		s->last_haptics_ms = now_ms;
		goOnRumble(s->handle, (uint8_t)u8_l, (uint8_t)u8_r);
	}
}

static bool rplay_h264_buffer_has_keyframe(const uint8_t *buf, size_t size)
{
	size_t i = 0;
	while (i + 3 < size)
	{
		size_t sc_len = 0;
		if (buf[i] == 0x00 && buf[i + 1] == 0x00)
		{
			if (buf[i + 2] == 0x01)
				sc_len = 3;
			else if (i + 4 < size && buf[i + 2] == 0x00 && buf[i + 3] == 0x01)
				sc_len = 4;
		}
		if (sc_len > 0)
		{
			size_t nal_idx = i + sc_len;
			if (nal_idx < size)
			{
				uint8_t nal_type = buf[nal_idx] & 0x1F;
				if (nal_type == 5 || nal_type == 7)
					return true;
			}
			i += sc_len;
		}
		else
		{
			i++;
		}
	}
	return false;
}

static bool rplay_hevc_buffer_has_keyframe(const uint8_t *buf, size_t size)
{
	size_t i = 0;
	while (i + 3 < size)
	{
		size_t sc_len = 0;
		if (buf[i] == 0x00 && buf[i + 1] == 0x00)
		{
			if (buf[i + 2] == 0x01)
				sc_len = 3;
			else if (i + 4 < size && buf[i + 2] == 0x00 && buf[i + 3] == 0x01)
				sc_len = 4;
		}
		if (sc_len > 0)
		{
			size_t nal_idx = i + sc_len;
			if (nal_idx + 1 < size)
			{
				uint8_t nal_type = (buf[nal_idx] >> 1) & 0x3F;
				if ((nal_type >= 16 && nal_type <= 21) || nal_type == 32 || nal_type == 33)
					return true;
			}
			i += sc_len;
		}
		else
		{
			i++;
		}
	}
	return false;
}

static bool rplay_video_cb(uint8_t *buf, size_t buf_size, int32_t frames_lost, bool frame_recovered, void *user)
{
	RPlaySession *s = (RPlaySession *)user;
	if (!s)
		return true;
	if (frames_lost > 0)
		atomic_fetch_add(&s->frames_lost, (uint_fast64_t)frames_lost);
	if (frame_recovered)
		atomic_fetch_add(&s->frames_recovered, 1);
	if (!buf || buf_size == 0)
		return true;

	bool is_keyframe = chiaki_codec_is_h265(s->session.connect_info.video_profile.codec)
		? rplay_hevc_buffer_has_keyframe(buf, buf_size)
		: rplay_h264_buffer_has_keyframe(buf, buf_size);
	goOnVideoSample(s->handle, (void *)buf, buf_size, is_keyframe);
	return true;
}

static void rplay_audio_header_cb(ChiakiAudioHeader *header, void *user)
{
	RPlaySession *s = (RPlaySession *)user;
	if (!s || !header)
		return;

	int channels = header->channels > 0 ? (int)header->channels : 2;
	int rate = header->rate > 0 ? (int)header->rate : 48000;
	atomic_store(&s->audio_channels, channels);
	atomic_store(&s->audio_rate, rate);
}

static void rplay_audio_frame_cb(uint8_t *buf, size_t buf_size, void *user)
{
	RPlaySession *s = (RPlaySession *)user;
	if (!s || !buf || buf_size == 0)
		return;

	int channels = atomic_load(&s->audio_channels);
	int rate = atomic_load(&s->audio_rate);
	if (channels <= 0)
		channels = 2;
	if (rate <= 0)
		rate = 48000;

	goOnAudioOpus(s->handle, (void *)buf, buf_size, channels, rate);
}

static void rplay_event_cb(ChiakiEvent *event, void *user)
{
	RPlaySession *s = (RPlaySession *)user;
	if (!s || !event)
		return;

	switch (event->type)
	{
		case CHIAKI_EVENT_CONNECTED:
			goOnEvent(s->handle, (char *)"streaming", (char *)"");
			break;
		case CHIAKI_EVENT_RUMBLE:
			goOnRumble(s->handle, event->rumble.left, event->rumble.right);
			break;
		case CHIAKI_EVENT_TRIGGER_EFFECTS:
			goOnTriggerEffects(
				s->handle,
				event->trigger_effects.type_left,
				(void *)event->trigger_effects.left,
				event->trigger_effects.type_right,
				(void *)event->trigger_effects.right);
			break;
		case CHIAKI_EVENT_LED_COLOR:
			goOnLED(s->handle, event->led_state[0], event->led_state[1], event->led_state[2]);
			break;
		case CHIAKI_EVENT_LOGIN_PIN_REQUEST:
			// The session thread now waits for chiaki_session_set_login_pin.
			goOnLoginPinRequest(s->handle, event->login_pin_request.pin_incorrect);
			break;
		case CHIAKI_EVENT_KEYBOARD_OPEN:
			goOnKeyboard(s->handle, 0, (char *)"");
			break;
		case CHIAKI_EVENT_KEYBOARD_TEXT_CHANGE:
			goOnKeyboard(s->handle, 1, event->keyboard.text_str ? (char *)event->keyboard.text_str : (char *)"");
			break;
		case CHIAKI_EVENT_KEYBOARD_REMOTE_CLOSE:
			goOnKeyboard(s->handle, 2, (char *)"");
			break;
		case CHIAKI_EVENT_QUIT:
		{
			bool is_err = chiaki_quit_reason_is_error(event->quit.reason);
			const char *state = is_err ? "error" : "ended";
			const char *reason = (event->quit.reason_str && event->quit.reason_str[0] != '\0')
				? event->quit.reason_str
				: chiaki_quit_reason_string(event->quit.reason);
			if (!reason)
				reason = "";
			goOnEvent(s->handle, (char *)state, (char *)reason);
			break;
		}
		default:
			break;
	}
}

RPlaySession *rplay_session_start(uintptr_t handle, const RPlaySessionConfig *cfg, ChiakiErrorCode *err_out)
{
	RPlaySession *s = (RPlaySession *)calloc(1, sizeof(RPlaySession));
	if (!s)
	{
		if (err_out)
			*err_out = CHIAKI_ERR_MEMORY;
		return NULL;
	}

	s->handle = handle;
	atomic_init(&s->audio_channels, 2);
	atomic_init(&s->audio_rate, 48000);
	atomic_init(&s->frames_lost, 0);
	atomic_init(&s->frames_recovered, 0);
	s->mic_muted = true;
	pthread_mutex_init(&s->mic_mutex, NULL);
	rplay_init_log(&s->log);

	ChiakiConnectInfo info;
	memset(&info, 0, sizeof(info));
	info.ps5 = cfg->ps5;
	info.host = cfg->host;

	size_t copy_len = cfg->regist_key_len;
	if (copy_len > CHIAKI_SESSION_AUTH_SIZE)
		copy_len = CHIAKI_SESSION_AUTH_SIZE;
	if (cfg->regist_key && copy_len > 0)
		memcpy(info.regist_key, cfg->regist_key, copy_len);

	if (cfg->morning)
		memcpy(info.morning, cfg->morning, sizeof(info.morning));

	chiaki_connect_video_profile_preset(
		&info.video_profile,
		(ChiakiVideoResolutionPreset)cfg->resolution_preset,
		(ChiakiVideoFPSPreset)cfg->fps_preset);
	info.video_profile.codec = (ChiakiCodec)cfg->codec;
	if (cfg->bitrate > 0)
		info.video_profile.bitrate = cfg->bitrate;

	info.video_profile_auto_downgrade = true;
	info.adaptive_resolutions = cfg->adaptive_resolutions;
	info.enable_keyboard = cfg->enable_keyboard;
	info.enable_dualsense = cfg->enable_dualsense;
	info.audio_video_disabled = CHIAKI_NONE_DISABLED;
	info.auto_regist = false;
	info.holepunch_session = NULL;
	info.rudp_sock = NULL;
	info.packet_loss_max = 0.05;
	info.enable_idr_on_fec_failure = true;

	ChiakiErrorCode err = chiaki_session_init(&s->session, &info, &s->log);
	if (err != CHIAKI_ERR_SUCCESS)
	{
		pthread_mutex_destroy(&s->mic_mutex);
		free(s);
		if (err_out)
			*err_out = err;
		return NULL;
	}

	chiaki_session_set_event_cb(&s->session, rplay_event_cb, s);
	chiaki_session_set_video_sample_cb(&s->session, rplay_video_cb, s);

	ChiakiAudioSink audio_sink;
	memset(&audio_sink, 0, sizeof(audio_sink));
	audio_sink.user = s;
	audio_sink.header_cb = rplay_audio_header_cb;
	audio_sink.frame_cb = rplay_audio_frame_cb;
	chiaki_session_set_audio_sink(&s->session, &audio_sink);

	ChiakiAudioSink haptics_sink;
	memset(&haptics_sink, 0, sizeof(haptics_sink));
	haptics_sink.user = s;
	haptics_sink.frame_cb = rplay_haptics_frame_cb;
	chiaki_session_set_haptics_sink(&s->session, &haptics_sink);

	err = chiaki_session_start(&s->session);
	if (err != CHIAKI_ERR_SUCCESS)
	{
		chiaki_session_fini(&s->session);
		pthread_mutex_destroy(&s->mic_mutex);
		free(s);
		if (err_out)
			*err_out = err;
		return NULL;
	}

	if (err_out)
		*err_out = CHIAKI_ERR_SUCCESS;
	return s;
}

ChiakiErrorCode rplay_session_set_controller_state(RPlaySession *s, const ChiakiControllerState *state)
{
	if (!s || !state)
		return CHIAKI_ERR_INVALID_DATA;
	ChiakiControllerState copy = *state;
	return chiaki_session_set_controller_state(&s->session, &copy);
}

ChiakiErrorCode rplay_session_toggle_mic(RPlaySession *s, bool muted)
{
	if (!s)
		return CHIAKI_ERR_INVALID_DATA;

	pthread_mutex_lock(&s->mic_mutex);
	s->mic_muted = muted;
	if (!muted)
	{
		if (!s->mic_encoder_ready)
		{
			chiaki_opus_encoder_init(&s->opus_encoder, &s->log);
			ChiakiAudioHeader mic_hdr;
			chiaki_audio_header_set(&mic_hdr, 2, 16, 48000, 480);
			chiaki_opus_encoder_header(&mic_hdr, &s->opus_encoder, &s->session);
			s->mic_encoder_ready = true;
		}
		if (!s->mic_connected)
		{
			chiaki_session_connect_microphone(&s->session);
			s->mic_connected = true;
		}
	}
	pthread_mutex_unlock(&s->mic_mutex);

	return chiaki_session_toggle_microphone(&s->session, muted);
}

ChiakiErrorCode rplay_session_send_mic_pcm(RPlaySession *s, const uint8_t *mono_pcm_le, size_t byte_len)
{
	if (!s || !mono_pcm_le || byte_len < 960)
		return CHIAKI_ERR_INVALID_DATA;

	const size_t chunk_bytes = 480 * 2;
	int16_t stereo_buf[480 * 2];

	pthread_mutex_lock(&s->mic_mutex);
	if (s->mic_muted || !s->mic_encoder_ready)
	{
		pthread_mutex_unlock(&s->mic_mutex);
		return CHIAKI_ERR_SUCCESS;
	}

	for (size_t off = 0; off + chunk_bytes <= byte_len; off += chunk_bytes)
	{
		for (size_t i = 0; i < 480; i++)
		{
			uint16_t raw = (uint16_t)mono_pcm_le[off + i * 2] | ((uint16_t)mono_pcm_le[off + i * 2 + 1] << 8);
			int16_t sample = (int16_t)raw;
			stereo_buf[i * 2] = sample;
			stereo_buf[i * 2 + 1] = sample;
		}
		chiaki_opus_encoder_frame(stereo_buf, &s->opus_encoder);
	}
	pthread_mutex_unlock(&s->mic_mutex);

	return CHIAKI_ERR_SUCCESS;
}

ChiakiErrorCode rplay_session_request_keyframe(RPlaySession *s)
{
	if (!s)
		return CHIAKI_ERR_INVALID_DATA;
	return chiaki_session_request_idr(&s->session);
}

void rplay_session_set_client_congestion(RPlaySession *s, double loss)
{
	if (!s)
		return;
	chiaki_session_set_external_loss(&s->session, loss);
}

ChiakiErrorCode rplay_session_goto_sleep(RPlaySession *s)
{
	if (!s)
		return CHIAKI_ERR_INVALID_DATA;
	return chiaki_session_goto_bed(&s->session);
}

ChiakiErrorCode rplay_session_set_login_pin(RPlaySession *s, const char *pin)
{
	if (!s || !pin)
		return CHIAKI_ERR_INVALID_DATA;
	return chiaki_session_set_login_pin(&s->session, (const uint8_t *)pin, strlen(pin));
}

ChiakiErrorCode rplay_session_keyboard_set_text(RPlaySession *s, const char *text)
{
	if (!s || !text)
		return CHIAKI_ERR_INVALID_DATA;
	return chiaki_session_keyboard_set_text(&s->session, text);
}

ChiakiErrorCode rplay_session_keyboard_accept(RPlaySession *s)
{
	if (!s)
		return CHIAKI_ERR_INVALID_DATA;
	return chiaki_session_keyboard_accept(&s->session);
}

ChiakiErrorCode rplay_session_keyboard_reject(RPlaySession *s)
{
	if (!s)
		return CHIAKI_ERR_INVALID_DATA;
	return chiaki_session_keyboard_reject(&s->session);
}

void rplay_session_get_stats(RPlaySession *s, RPlayStreamStats *out)
{
	if (!out)
		return;
	memset(out, 0, sizeof(*out));
	if (!s)
		return;
	// libchiaki's own GUI polls these fields the same way, without a lock.
	out->bitrate_mbps = s->session.stream_connection.measured_bitrate;
	out->packet_loss = s->session.stream_connection.congestion_control.packet_loss;
	out->rtt_us = s->session.rtt_us;
	out->frames_lost = (uint64_t)atomic_load(&s->frames_lost);
	out->frames_recovered = (uint64_t)atomic_load(&s->frames_recovered);
}

void rplay_session_stop_and_free(RPlaySession *s)
{
	if (!s)
		return;
	chiaki_session_stop(&s->session);
	chiaki_session_join(&s->session);

	pthread_mutex_lock(&s->mic_mutex);
	if (s->mic_encoder_ready)
	{
		chiaki_opus_encoder_fini(&s->opus_encoder);
		s->mic_encoder_ready = false;
	}
	pthread_mutex_unlock(&s->mic_mutex);
	pthread_mutex_destroy(&s->mic_mutex);

	chiaki_session_fini(&s->session);
	free(s);
}
