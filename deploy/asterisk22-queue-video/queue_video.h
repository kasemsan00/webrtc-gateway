/*
 * SPDX-License-Identifier: GPL-2.0-only
 * File MOH video for Asterisk 15.5.0 chan_sip and 22.10.1 PJSIP.
 * Included by res_musiconhold.c. No worker, new socket or encoder per call.
 */
#ifndef K2_QUEUE_VIDEO_H
#define K2_QUEUE_VIDEO_H

#include <time.h>
#include "asterisk/format_cache.h"
#include "asterisk/format_cap.h"
#include "asterisk/stream.h"
#include "queue_clip.h"
#define QV_MAX_NAL 1100
#define QV_FPS 25
struct qv_frame {
	unsigned int index, step;
};

struct queue_video {
	int64_t due;
	unsigned int frames, next, active;
};

static int qv_can_send(struct ast_channel *chan)
{
#ifdef K2_CHAN_SIP
	/* chan_sip negotiates through the channel's native format set. */
	struct ast_format_cap *caps = ast_channel_nativeformats(chan);
	return caps && ast_format_cap_iscompatible_format(caps, ast_format_h264) != AST_FORMAT_CMP_NOT_EQUAL;
#else
	struct ast_stream_topology *topology = ast_channel_get_stream_topology(chan);
	struct ast_stream *stream = topology
		? ast_stream_topology_get_first_stream_by_type(topology, AST_MEDIA_TYPE_VIDEO) : NULL;
	const struct ast_format_cap *formats = stream ? ast_stream_get_formats(stream) : NULL;
	return formats && (ast_stream_get_state(stream) == AST_STREAM_STATE_SENDRECV
			|| ast_stream_get_state(stream) == AST_STREAM_STATE_SENDONLY)
		&& ast_format_cap_iscompatible_format(formats, ast_format_h264) != AST_FORMAT_CMP_NOT_EQUAL;
#endif
}

static void qv_stop(struct ast_channel *chan, struct queue_video *q)
{
	if (q->active) {
		q->active = 0;
		ast_verb(3, "K2 queue video stop on %s, frames=%u\n", ast_channel_name(chan), q->frames);
	}
}

/* Consume the dialplan flag once so later holds stay audio-only. */
static void qv_start(struct ast_channel *chan, struct queue_video *q)
{
	const char *enabled = pbx_builtin_getvar_helper(chan, "K2_QUEUE_VIDEO");
	memset(q, 0, sizeof(*q));
	if (ast_strlen_zero(enabled) || !ast_true(enabled)) {
		return;
	}
	pbx_builtin_setvar_helper(chan, "K2_QUEUE_VIDEO", NULL);
	q->active = qv_can_send(chan);
	ast_verb(3, "K2 queue video start on %s, enabled=%u\n", ast_channel_name(chan), q->active);
}

static int qv_claim(struct ast_channel *chan, struct queue_video *q, struct qv_frame *out)
{
	struct timespec ts;
	int64_t now;

	if (!q->active || !ast_test_flag(ast_channel_flags(chan), AST_FLAG_MOH)
		|| ast_check_hangup(chan) || clock_gettime(CLOCK_MONOTONIC, &ts)) {
		return 0;
	}
	now = (int64_t)ts.tv_sec * 1000000000LL + ts.tv_nsec;
	if (now < q->due) {
		return 0;
	}
	if (!q->due || now - q->due >= 2000000000LL / QV_FPS) {
		q->due = now;
		q->next = 0;
	}
	out->step = 90000U / QV_FPS;
	q->due += 1000000000LL / QV_FPS;
	out->index = q->next;
	q->next = (q->next + 1) % QV_FPS;
	q->frames++;
	return 1;
}

/* The channel is unlocked for ast_write. Only the first NAL advances
 * the clock. ast_write can prepend a header and mutate the data. */
static int qv_write(struct ast_channel *chan, struct qv_frame *v)
{
	unsigned char buf[AST_FRIENDLY_OFFSET + QV_MAX_NAL];
	unsigned int k, len;
	unsigned int count = qv_frames[v->index].count;
	int rc = 0;
	for (k = 0; k < count; ++k) {
		const unsigned char *payload;
		struct ast_frame frame = {
			.frametype = AST_FRAME_VIDEO,
			.subclass.format = ast_format_h264,
			.src = "K2QueueVideo",
			.samples = k ? 0 : v->step,
		};
		unsigned int packet = qv_frames[v->index].start + k;
		len = qv_nals[packet].size;
		payload = qv_bytes + qv_nals[packet].start;
		if (len > QV_MAX_NAL) {
			rc = -1;
			break;
		}
		frame.subclass.frame_ending = k + 1 == count;
		AST_FRAME_SET_BUFFER(&frame, buf, AST_FRIENDLY_OFFSET, len);
		memcpy(frame.data.ptr, payload, len);
		if (ast_write(chan, &frame) < 0) {
			rc = -1;
			break;
		}
	}
	return rc;
}
#endif
