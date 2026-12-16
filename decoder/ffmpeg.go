package decoder

/*
#cgo CFLAGS: -I${SRCDIR}/../.tools/ffmpeg-min/include
#cgo LDFLAGS: -L${SRCDIR}/../.tools/ffmpeg-min/lib -lavformat -lavcodec -lavutil -lswscale -lswresample
#define COBJMACROS
#include <d3d11.h>
#include <libavutil/hwcontext_d3d11va.h>
#include <libavformat/avformat.h>
#include <libavcodec/avcodec.h>
#include <libavutil/imgutils.h>
#include <libavutil/pixdesc.h>
#include <libavutil/hwcontext.h>
#include <libswscale/swscale.h>
#include <stdlib.h>
#include <string.h>
#include <stdio.h>

// The policy of hardware decoding lives in Go: these decide whether a
// stream should go to the device, and remember one that failed on it.
int goHWAllowed(int codec, int profile, int width, int height, int maxWidth, int maxHeight);
void goHWFailed(int codec, int profile, int width, int height);
void goHWNote(const char *note);

typedef struct {
    AVFormatContext *fc;
    AVCodecContext  *cc;
    const AVCodec   *dec;
    struct SwsContext *sws;
    int swsFormat, swsBT709, swsFull; // what sws converts from
    AVPacket *pkt;
    AVFrame  *frm;
    AVFrame  *swfrm; // the device's frame, copied back to memory
    int stream;
    int width, height;
    int codecID, profile;
    int hw;        // frames come from the D3D11VA device
    int hwFails;   // transfers that failed since the last open

    // Zero copy: on the renderer's device (cd_set_device), the pictures
    // never leave it. Decoding keeps the device's frame in held, and
    // cd_present has the video processor draw it, as BGRA, into out, the
    // texture the renderer samples.
    int zc;
    AVFrame *held;
    ID3D11Texture2D *out;
    ID3D11VideoProcessorEnumerator *vpe;
    ID3D11VideoProcessor *vp;
    ID3D11VideoProcessorOutputView *ov;
    int vpW, vpH; // the input size vp was made for
    int64_t durationMs;
    double fps;
    int frameCount; // frames in the video track, 0 when the file does not say
    int64_t videoBitRate, audioBitRate;
    int hasAudio;
    int draining; // codec flushed, only buffered frames left

    // Subtitles of the first subtitle track, as text ready to show.
    AVCodecContext *sc;
    int subStream;
    int subCount;
    char *subText[256];
    unsigned char *subPix[256];
    int subW[256], subH[256], subX[256], subY[256];
    int64_t subStart[256];
    int64_t subEnd[256];
    int subASS[256]; // 0 plain text, 1 ASS text, 2 bitmap
    int subErr;
} cd_t;

// cd_seek moves the picture, flushing what the decoders held.
static int cd_seek(cd_t *c, int64_t ms);
static void cd_release_zc(cd_t *c);

static void cd_clear_subs(cd_t *c) {
    for (int i = 0; i < c->subCount; i++) {
        free(c->subText[i]);
        c->subText[i] = NULL;
        free(c->subPix[i]);
        c->subPix[i] = NULL;
    }
    c->subCount = 0;
}

// cd_device is the renderer's Direct3D 11 device, when Go was given it
// before the first stream opened.
static ID3D11Device *cd_device;

static void cd_set_device(uintptr_t d) {
    if (cd_device || !d) return;
    cd_device = (ID3D11Device *)d;
    ID3D11Device_AddRef(cd_device);
}

// cd_hw_device returns the D3D11VA device this process decodes on, or NULL
// when the machine has none. It is made once and shared by every stream:
// on the renderer's device when there is one, so that its textures are
// the renderer's to sample; FFmpeg's own otherwise.
static int cd_on_renderer; // the device below is cd_device

static AVBufferRef *cd_hw_device(void) {
    static AVBufferRef *dev;
    static int tried;
    if (!tried) {
        tried = 1;
        if (cd_device) {
            dev = av_hwdevice_ctx_alloc(AV_HWDEVICE_TYPE_D3D11VA);
            if (dev) {
                AVD3D11VADeviceContext *h = ((AVHWDeviceContext *)dev->data)->hwctx;
                h->device = cd_device;
                ID3D11Device_AddRef(cd_device);
                // Fails for a device made without video support.
                if (av_hwdevice_ctx_init(dev) < 0) av_buffer_unref(&dev);
            }
            cd_on_renderer = dev != NULL;
        } else if (av_hwdevice_ctx_create(&dev, AV_HWDEVICE_TYPE_D3D11VA, NULL, NULL, 0) < 0) {
            dev = NULL;
        }
    }
    return dev;
}

// cd_zero_copy reports whether pictures can stay on the device: decoding
// on the renderer's, not on one FFmpeg made before it was given.
static int cd_zero_copy(void) { return cd_hw_device() && cd_on_renderer; }

// cd_hw_limits returns the largest picture the device decodes, zero for
// what it does not say. Old integrated GPUs stop well below 4K.
static void cd_hw_limits(int *w, int *h) {
    *w = *h = 0;
    AVBufferRef *dev = cd_hw_device();
    if (!dev) return;
    AVHWFramesConstraints *c = av_hwdevice_get_hwframe_constraints(dev, NULL);
    if (!c) return;
    *w = c->max_width;
    *h = c->max_height;
    av_hwframe_constraints_free(&c);
}

// cd_hw_config reports whether this build carries a D3D11VA decoder for
// dec that takes a device context: the build, not the machine.
static int cd_hw_config(const AVCodec *dec) {
    for (int i = 0; ; i++) {
        const AVCodecHWConfig *cfg = avcodec_get_hw_config(dec, i);
        if (!cfg) return 0;
        if (cfg->device_type == AV_HWDEVICE_TYPE_D3D11VA &&
            (cfg->methods & AV_CODEC_HW_CONFIG_METHOD_HW_DEVICE_CTX)) return 1;
    }
}

// cd_get_format takes the device's format when FFmpeg offers it, and the
// codec's first otherwise: a stream the driver will not take decodes on
// the CPU from here, without reopening anything.
static enum AVPixelFormat cd_get_format(AVCodecContext *cc, const enum AVPixelFormat *fmts) {
    for (const enum AVPixelFormat *p = fmts; *p != AV_PIX_FMT_NONE; p++) {
        if (*p == AV_PIX_FMT_D3D11) return *p;
    }
    return fmts[0];
}

// cd_open_codec opens the video decoder afresh, on the device when hw is
// set. Opening again is how a stream moves between the two.
static int cd_open_codec(cd_t *c, int hw) {
    AVStream *st = c->fc->streams[c->stream];
    if (c->cc) avcodec_free_context(&c->cc);
    c->cc = avcodec_alloc_context3(c->dec);
    if (!c->cc) return AVERROR(ENOMEM);
    int e = avcodec_parameters_to_context(c->cc, st->codecpar);
    if (e < 0) return e;
    if (hw) {
        c->cc->hw_device_ctx = av_buffer_ref(cd_hw_device());
        if (!c->cc->hw_device_ctx) return AVERROR_EXTERNAL;
        c->cc->get_format = cd_get_format;
        // The frame held for cd_present keeps a surface of the pool.
        if (cd_zero_copy()) c->cc->extra_hw_frames = 2;
    }
    c->cc->thread_count = 8; // enough for 1080p, and far less memory than one per core
    c->cc->thread_type = FF_THREAD_FRAME | FF_THREAD_SLICE;
    e = avcodec_open2(c->cc, c->dec, NULL);
    c->hw = hw && e >= 0;
    c->hwFails = 0;
    return e;
}

// cd_bt709 reports whether f's colors are BT.709's: as the stream says, and
// for HD that says nothing, as players take it. Both paths convert by it,
// so a stream that falls back to the CPU keeps its colors.
static int cd_bt709(const AVFrame *f) {
    switch (f->colorspace) {
    case AVCOL_SPC_BT709:
    case AVCOL_SPC_BT2020_NCL:
    case AVCOL_SPC_BT2020_CL:
        return 1;
    case AVCOL_SPC_UNSPECIFIED:
        return f->height >= 720;
    default:
        return 0;
    }
}

// cd_d3d returns FFmpeg's view of the device: the device, its contexts and
// the lock its decoding threads hold over them.
static AVD3D11VADeviceContext *cd_d3d(void) {
    return ((AVHWDeviceContext *)cd_hw_device()->data)->hwctx;
}

static void cd_release_vp(cd_t *c) {
    if (c->ov) { ID3D11VideoProcessorOutputView_Release(c->ov); c->ov = NULL; }
    if (c->vp) { ID3D11VideoProcessor_Release(c->vp); c->vp = NULL; }
    if (c->vpe) { ID3D11VideoProcessorEnumerator_Release(c->vpe); c->vpe = NULL; }
    c->vpW = c->vpH = 0;
}

// cd_release_zc lets go of the zero-copy path: the renderer keeps its own
// reference to out for as long as it shows it.
static void cd_release_zc(cd_t *c) {
    cd_release_vp(c);
    if (c->held) av_frame_free(&c->held);
    if (c->out) { ID3D11Texture2D_Release(c->out); c->out = NULL; }
    c->zc = 0;
}

// cd_make_out makes the texture the pictures are drawn into, the stream's
// size in BGRA, which the video processor draws and the renderer samples.
static int cd_make_out(cd_t *c) {
    D3D11_TEXTURE2D_DESC d = {0};
    d.Width = c->width;
    d.Height = c->height;
    d.MipLevels = 1;
    d.ArraySize = 1;
    d.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
    d.SampleDesc.Count = 1;
    d.Usage = D3D11_USAGE_DEFAULT;
    d.BindFlags = D3D11_BIND_RENDER_TARGET | D3D11_BIND_SHADER_RESOURCE;
    c->held = av_frame_alloc();
    if (!c->held) return -1;
    return FAILED(ID3D11Device_CreateTexture2D(cd_device, &d, NULL, &c->out)) ? -1 : 0;
}

// cd_make_vp makes the video processor for pictures of w×h, drawing them
// into out at its size.
static int cd_make_vp(cd_t *c, AVD3D11VADeviceContext *h, int w, int h_, DXGI_FORMAT in, char *err, int errlen) {
    cd_release_vp(c);
    D3D11_VIDEO_PROCESSOR_CONTENT_DESC cd = {0};
    cd.InputFrameFormat = D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE;
    cd.InputWidth = w;
    cd.InputHeight = h_;
    cd.OutputWidth = c->width;
    cd.OutputHeight = c->height;
    cd.InputFrameRate.Numerator = cd.OutputFrameRate.Numerator = 30;
    cd.InputFrameRate.Denominator = cd.OutputFrameRate.Denominator = 1;
    cd.Usage = D3D11_VIDEO_USAGE_PLAYBACK_NORMAL;
    HRESULT hr = ID3D11VideoDevice_CreateVideoProcessorEnumerator(h->video_device, &cd, &c->vpe);
    if (FAILED(hr)) { snprintf(err, errlen, "no video processor (0x%08lx)", (unsigned long)hr); return -1; }
    UINT flags = 0;
    if (FAILED(ID3D11VideoProcessorEnumerator_CheckVideoProcessorFormat(c->vpe, in, &flags)) ||
        !(flags & D3D11_VIDEO_PROCESSOR_FORMAT_SUPPORT_INPUT)) {
        snprintf(err, errlen, "the video processor does not take format %d", (int)in);
        cd_release_vp(c);
        return -1;
    }
    hr = ID3D11VideoDevice_CreateVideoProcessor(h->video_device, c->vpe, 0, &c->vp);
    if (FAILED(hr)) { snprintf(err, errlen, "no video processor (0x%08lx)", (unsigned long)hr); cd_release_vp(c); return -1; }
    D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC od = {0};
    od.ViewDimension = D3D11_VPOV_DIMENSION_TEXTURE2D;
    hr = ID3D11VideoDevice_CreateVideoProcessorOutputView(h->video_device, (ID3D11Resource *)c->out, c->vpe, &od, &c->ov);
    if (FAILED(hr)) { snprintf(err, errlen, "no output view (0x%08lx)", (unsigned long)hr); cd_release_vp(c); return -1; }
    // Video stays at its own rate: no frames made up between them.
    ID3D11VideoContext_VideoProcessorSetStreamAutoProcessingMode(h->video_context, c->vp, 0, FALSE);
    c->vpW = w;
    c->vpH = h_;
    return 0;
}

// cd_present draws the frame decoded last into out, converting it to RGB
// on the GPU, and lets go of the decoder's surface. 0 = drawn, -2 = the
// device could not (err set).
static int cd_present(cd_t *c, char *err, int errlen) {
    AVFrame *f = c->held;
    if (!c->zc || !f || !f->buf[0]) { snprintf(err, errlen, "no picture held"); return -2; }
    if (f->format != AV_PIX_FMT_D3D11) { snprintf(err, errlen, "the driver decoded this stream in memory"); return -2; }
    AVD3D11VADeviceContext *h = cd_d3d();
    ID3D11Texture2D *tex = (ID3D11Texture2D *)f->data[0];
    UINT slice = (UINT)(intptr_t)f->data[1];
    D3D11_TEXTURE2D_DESC td;
    ID3D11Texture2D_GetDesc(tex, &td);
    int rc = 0;
    h->lock(h->lock_ctx);
    if ((!c->vp || c->vpW != f->width || c->vpH != f->height) &&
        cd_make_vp(c, h, f->width, f->height, td.Format, err, errlen) < 0) {
        rc = -2;
        goto done;
    }
    D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC id = {0};
    id.ViewDimension = D3D11_VPIV_DIMENSION_TEXTURE2D;
    id.Texture2D.ArraySlice = slice;
    ID3D11VideoProcessorInputView *iv = NULL;
    HRESULT hr = ID3D11VideoDevice_CreateVideoProcessorInputView(h->video_device, (ID3D11Resource *)tex, c->vpe, &id, &iv);
    if (FAILED(hr)) { snprintf(err, errlen, "no input view (0x%08lx)", (unsigned long)hr); rc = -2; goto done; }
    // The stream's matrix (cd_bt709) and range. Full-range RGB out.
    D3D11_VIDEO_PROCESSOR_COLOR_SPACE in = {0};
    in.YCbCr_Matrix = cd_bt709(f) ? 1 : 0;
    in.Nominal_Range = f->color_range == AVCOL_RANGE_JPEG ? D3D11_VIDEO_PROCESSOR_NOMINAL_RANGE_0_255
                                                          : D3D11_VIDEO_PROCESSOR_NOMINAL_RANGE_16_235;
    ID3D11VideoContext_VideoProcessorSetStreamColorSpace(h->video_context, c->vp, 0, &in);
    D3D11_VIDEO_PROCESSOR_COLOR_SPACE out = {0};
    ID3D11VideoContext_VideoProcessorSetOutputColorSpace(h->video_context, c->vp, &out);
    ID3D11VideoContext_VideoProcessorSetStreamFrameFormat(h->video_context, c->vp, 0, D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE);
    // The surface is padded past the picture (1080 rows in 1088).
    RECT src = {0, 0, f->width, f->height};
    ID3D11VideoContext_VideoProcessorSetStreamSourceRect(h->video_context, c->vp, 0, TRUE, &src);
    RECT dst = {0, 0, c->width, c->height};
    ID3D11VideoContext_VideoProcessorSetStreamDestRect(h->video_context, c->vp, 0, TRUE, &dst);
    ID3D11VideoContext_VideoProcessorSetOutputTargetRect(h->video_context, c->vp, TRUE, &dst);
    D3D11_VIDEO_PROCESSOR_STREAM s = {0};
    s.Enable = TRUE;
    s.pInputSurface = iv;
    hr = ID3D11VideoContext_VideoProcessorBlt(h->video_context, c->vp, c->ov, 0, 1, &s);
    ID3D11VideoProcessorInputView_Release(iv);
    if (FAILED(hr)) { snprintf(err, errlen, "the video processor failed (0x%08lx)", (unsigned long)hr); rc = -2; }
done:
    h->unlock(h->lock_ctx);
    // The draw is queued before anything later decoded into the surface.
    av_frame_unref(c->held);
    return rc;
}

// cd_snapshot copies the picture in out to dst as RGBA, waiting for the
// GPU: for the rare picture the CPU needs, as the one under the end screen.
static int cd_snapshot(cd_t *c, uint8_t *dst) {
    if (!c->out) return -1;
    AVD3D11VADeviceContext *h = cd_d3d();
    D3D11_TEXTURE2D_DESC d;
    ID3D11Texture2D_GetDesc(c->out, &d);
    d.Usage = D3D11_USAGE_STAGING;
    d.BindFlags = 0;
    d.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
    ID3D11Texture2D *st = NULL;
    if (FAILED(ID3D11Device_CreateTexture2D(cd_device, &d, NULL, &st))) return -1;
    int rc = -1;
    h->lock(h->lock_ctx);
    ID3D11DeviceContext_CopyResource(h->device_context, (ID3D11Resource *)st, (ID3D11Resource *)c->out);
    D3D11_MAPPED_SUBRESOURCE m;
    if (SUCCEEDED(ID3D11DeviceContext_Map(h->device_context, (ID3D11Resource *)st, 0, D3D11_MAP_READ, 0, &m))) {
        for (UINT y = 0; y < d.Height; y++) {
            const uint8_t *s = (const uint8_t *)m.pData + (size_t)y * m.RowPitch;
            uint8_t *o = dst + (size_t)y * d.Width * 4;
            for (UINT x = 0; x < d.Width; x++, s += 4, o += 4) {
                o[0] = s[2]; o[1] = s[1]; o[2] = s[0]; o[3] = 255;
            }
        }
        ID3D11DeviceContext_Unmap(h->device_context, (ID3D11Resource *)st, 0);
        rc = 0;
    }
    h->unlock(h->lock_ctx);
    ID3D11Texture2D_Release(st);
    return rc;
}

static int cd_zc(cd_t *c) { return c->zc; }
static uintptr_t cd_out(cd_t *c) { return (uintptr_t)c->out; }

// cd_switch_cpu gives up on the device for this file and continues on the
// CPU at ms, so that a picture that will not come never stalls playback.
static int cd_switch_cpu(cd_t *c, int64_t ms) {
    goHWFailed(c->codecID, c->profile, c->width, c->height);
    cd_release_zc(c);
    int e = cd_open_codec(c, 0);
    if (e < 0) return e;
    if (c->swfrm) av_frame_free(&c->swfrm);
    if (c->sws) { sws_freeContext(c->sws); c->sws = NULL; c->swsFormat = 0; }
    return cd_seek(c, ms);
}

// cd_slot makes room for one more event, dropping the oldest when full.
static int cd_slot(cd_t *c) {
    if (c->subCount == 256) {
        free(c->subText[0]);
        free(c->subPix[0]);
        memmove(c->subText, c->subText + 1, sizeof(char *) * 255);
        memmove(c->subPix, c->subPix + 1, sizeof(unsigned char *) * 255);
        memmove(c->subW, c->subW + 1, sizeof(int) * 255);
        memmove(c->subH, c->subH + 1, sizeof(int) * 255);
        memmove(c->subX, c->subX + 1, sizeof(int) * 255);
        memmove(c->subY, c->subY + 1, sizeof(int) * 255);
        memmove(c->subStart, c->subStart + 1, sizeof(int64_t) * 255);
        memmove(c->subEnd, c->subEnd + 1, sizeof(int64_t) * 255);
        memmove(c->subASS, c->subASS + 1, sizeof(int) * 255);
        c->subCount = 255;
    }
    int i = c->subCount++;
    c->subText[i] = NULL;
    c->subPix[i] = NULL;
    c->subW[i] = c->subH[i] = c->subX[i] = c->subY[i] = 0;
    return i;
}

// cd_push_bmp queues a picture subtitle: already RGBA, at x, y of the
// video's frame.
static void cd_push_bmp(cd_t *c, int64_t start, int64_t end, int x, int y, int w, int h, unsigned char *rgba) {
    for (int i = c->subCount - 1; i >= 0 && i >= c->subCount - 64; i--) {
        if (c->subASS[i] == 2 && c->subStart[i] == start && c->subEnd[i] == end &&
            c->subX[i] == x && c->subY[i] == y && c->subW[i] == w && c->subH[i] == h) {
            free(rgba); // read again after a seek
            return;
        }
    }
    int i = cd_slot(c);
    c->subStart[i] = start;
    c->subEnd[i] = end;
    c->subASS[i] = 2;
    c->subPix[i] = rgba;
    c->subW[i] = w;
    c->subH[i] = h;
    c->subX[i] = x;
    c->subY[i] = y;
}

static void cd_push_sub(cd_t *c, int64_t start, int64_t end, int ass, const char *text) {
    for (int i = c->subCount - 1; i >= 0 && i >= c->subCount - 64; i--) {
        if (c->subASS[i] != 2 && c->subStart[i] == start && c->subEnd[i] == end &&
            c->subText[i] && !strcmp(c->subText[i], text)) {
            return; // read again after a seek
        }
    }
    int i = cd_slot(c);
    c->subText[i] = strdup(text);
    c->subStart[i] = start;
    c->subEnd[i] = end;
    c->subASS[i] = ass;
}

// cd_close_last_bmp ends the picture subtitle still showing at t: picture
// subtitles stay until the next display set, not for a fixed time.
static void cd_close_last_bmp(cd_t *c, int64_t t) {
    for (int i = c->subCount - 1; i >= 0; i--) {
        if (c->subASS[i] != 2) continue;
        if (c->subEnd[i] > t) c->subEnd[i] = t;
        return;
    }
}

// cd_decode_sub turns one subtitle packet into events. Subtitle packets carry
// their text; the times come from the packet, since most decoders leave them
// out.
static void cd_decode_sub(cd_t *c, AVPacket *pkt) {
    AVSubtitle sub = {0};
    int got = 0;
    if (avcodec_decode_subtitle2(c->sc, &sub, &got, pkt) < 0 || !got) {
        avsubtitle_free(&sub);
        return;
    }
    AVStream *st = c->fc->streams[c->subStream];
    int64_t start = 0, end = 0;
    if (pkt->pts != AV_NOPTS_VALUE) {
        start = av_rescale_q(pkt->pts, st->time_base, (AVRational){1, 1000});
    }
    if (pkt->duration > 0) {
        end = start + av_rescale_q(pkt->duration, st->time_base, (AVRational){1, 1000});
    }
    if (sub.end_display_time > sub.start_display_time) {
        start += sub.start_display_time;
        end = start + (sub.end_display_time - sub.start_display_time);
    }
    if (end <= start || end - start > 60000) end = start + 3000; // closed by the next event
    if (sub.num_rects == 0) { // a display set that clears the screen
        cd_close_last_bmp(c, start);
        avsubtitle_free(&sub);
        return;
    }
    for (unsigned i = 0; i < sub.num_rects; i++) {
        AVSubtitleRect *r = sub.rects[i];
        if (r->type == SUBTITLE_BITMAP && r->data[0] && r->data[1] && r->w > 0 && r->h > 0) {
            uint32_t *pal = (uint32_t *)r->data[1];
            unsigned char *rgba = malloc((size_t)r->w * r->h * 4);
            if (rgba) {
                for (int yy = 0; yy < r->h; yy++) {
                    const uint8_t *src = r->data[0] + (size_t)yy * r->linesize[0];
                    unsigned char *dst = rgba + (size_t)yy * r->w * 4;
                    for (int xx = 0; xx < r->w; xx++) {
                        uint32_t v = pal[src[xx]];
                        dst[xx * 4 + 0] = (v >> 16) & 0xFF; // red
                        dst[xx * 4 + 1] = (v >> 8) & 0xFF;  // green
                        dst[xx * 4 + 2] = v & 0xFF;         // blue
                        dst[xx * 4 + 3] = (v >> 24) & 0xFF; // alpha
                    }
                }
                cd_close_last_bmp(c, start);
                cd_push_bmp(c, start, end, r->x, r->y, r->w, r->h, rgba);
            }
            continue;
        }
        const char *text = r->ass ? r->ass : r->text;
        if (!text || !*text) continue;
        cd_push_sub(c, start, end, r->ass ? 1 : 0, text);
    }
    avsubtitle_free(&sub);
}

static void cd_close(cd_t *c) {
    cd_clear_subs(c);
    cd_release_zc(c);
    if (c->sc) avcodec_free_context(&c->sc);
    if (c->sws) sws_freeContext(c->sws);
    if (c->swfrm) av_frame_free(&c->swfrm);
    if (c->frm) av_frame_free(&c->frm);
    if (c->pkt) av_packet_free(&c->pkt);
    if (c->cc) avcodec_free_context(&c->cc);
    if (c->fc) avformat_close_input(&c->fc);
    free(c);
}

static int cd_open(const char *path, int wantHW, cd_t **out, char *err, int errlen) {
    av_log_set_level(AV_LOG_ERROR);
    cd_t *c = calloc(1, sizeof(cd_t));
    if (!c) return -1;
    int e = avformat_open_input(&c->fc, path, NULL, NULL);
    if (e < 0) { av_strerror(e, err, errlen); cd_close(c); return -1; }
    // MP4/MOV headers already describe the streams. Probing them again
    // decodes packets only to discard the results before our first frame.
    int headerVideo = av_find_best_stream(c->fc, AVMEDIA_TYPE_VIDEO, -1, -1, NULL, 0);
    int complete = headerVideo >= 0 && strstr(c->fc->iformat->name, "mov") &&
        c->fc->streams[headerVideo]->codecpar->width > 0 &&
        c->fc->streams[headerVideo]->codecpar->height > 0 &&
        c->fc->streams[headerVideo]->codecpar->codec_id != AV_CODEC_ID_NONE;
    if (!complete) {
        e = avformat_find_stream_info(c->fc, NULL);
        if (e < 0) { av_strerror(e, err, errlen); cd_close(c); return -1; }
    }
    c->stream = av_find_best_stream(c->fc, AVMEDIA_TYPE_VIDEO, -1, -1, NULL, 0);
    if (c->stream < 0) { snprintf(err, errlen, "no video stream"); cd_close(c); return -1; }
    AVStream *st = c->fc->streams[c->stream];
    const AVCodec *dec = avcodec_find_decoder(st->codecpar->codec_id);
    if (!dec) { snprintf(err, errlen, "no decoder"); cd_close(c); return -1; }
    c->dec = dec;
    c->codecID = st->codecpar->codec_id;
    c->profile = st->codecpar->profile;
    // The device is asked only when this build has the decoder for this
    // codec, the machine has a device, the stream fits what it decodes
    // and Go's policy says yes. Everything else opens on the CPU.
    int hw = 0;
    if (wantHW && cd_hw_config(dec) && cd_hw_device()) {
        int maxW, maxH;
        cd_hw_limits(&maxW, &maxH);
        hw = goHWAllowed(c->codecID, c->profile, st->codecpar->width, st->codecpar->height, maxW, maxH);
    }
    e = cd_open_codec(c, hw);
    if (e < 0 && hw) {
        // Opened, but the driver would not take this stream after all.
        goHWFailed(c->codecID, c->profile, st->codecpar->width, st->codecpar->height);
        e = cd_open_codec(c, 0);
    }
    if (e < 0) { av_strerror(e, err, errlen); cd_close(c); return -1; }
    c->width = c->cc->width;
    c->height = c->cc->height;
    // On the renderer's device the pictures stay there. Without a texture
    // to draw them into, they are copied back as they would be otherwise.
    if (c->hw && cd_zero_copy()) {
        if (cd_make_out(c) == 0) c->zc = 1;
        else cd_release_zc(c);
    }
    if (c->fc->duration > 0) c->durationMs = c->fc->duration / (AV_TIME_BASE / 1000);
    if (st->duration > 0) c->durationMs = av_rescale_q(st->duration, st->time_base, (AVRational){1, 1000});
    AVRational fr = st->avg_frame_rate;
    if (fr.num <= 0 || fr.den <= 0) fr = av_guess_frame_rate(c->fc, st, NULL);
    if (fr.num > 0 && fr.den > 0) c->fps = av_q2d(fr);
    // The track's own count is the honest one: a container may run longer
    // than its pictures, as the test clips do.
    if (st->nb_frames > 0) {
        c->frameCount = (int)st->nb_frames;
    } else if (c->fps > 0 && c->durationMs > 0) {
        c->frameCount = (int)((double)c->durationMs / 1000.0 * c->fps + 0.5);
    }
    c->videoBitRate = st->codecpar->bit_rate;
    int audio = av_find_best_stream(c->fc, AVMEDIA_TYPE_AUDIO, -1, -1, NULL, 0);
    c->hasAudio = audio >= 0;
    if (audio >= 0) c->audioBitRate = c->fc->streams[audio]->codecpar->bit_rate;
    c->subStream = av_find_best_stream(c->fc, AVMEDIA_TYPE_SUBTITLE, -1, -1, NULL, 0);
    if (c->subStream >= 0) {
        AVStream *ss = c->fc->streams[c->subStream];
        const AVCodec *sdec = avcodec_find_decoder(ss->codecpar->codec_id);
        if (!sdec) c->subErr = -1000;
        if (sdec) {
            c->sc = avcodec_alloc_context3(sdec);
            if (c->sc) {
                c->subErr = avcodec_parameters_to_context(c->sc, ss->codecpar);
                if (c->subErr >= 0) c->subErr = avcodec_open2(c->sc, sdec, NULL);
                if (c->subErr < 0) avcodec_free_context(&c->sc);
            }
        }
    }
    c->pkt = av_packet_alloc();
    c->frm = av_frame_alloc();
    if (!c->pkt || !c->frm) { snprintf(err, errlen, "no memory"); cd_close(c); return -1; }
    *out = c;
    return 0;
}

// cd_to_rgba converts frm into dst (width*height*4 bytes). A frame the
// device decoded is first copied back to memory, which is the price of
// keeping the picture on the CPU side of the renderer.
static int cd_to_rgba(cd_t *c, AVFrame *frm, uint8_t *dst, char *err, int errlen) {
    AVFrame *src = frm;
    if (frm->format == AV_PIX_FMT_D3D11) {
        if (!c->swfrm && !(c->swfrm = av_frame_alloc())) { snprintf(err, errlen, "no memory"); return -1; }
        // The frame keeps its buffers between pictures: allocating them
        // again, and a staging texture with them, costs more than the copy.
        if (c->swfrm->format != AV_PIX_FMT_NONE &&
            (c->swfrm->width != frm->width || c->swfrm->height != frm->height)) {
            av_frame_unref(c->swfrm);
        }
        int e = av_hwframe_transfer_data(c->swfrm, frm, 0);
        if (e < 0) { av_strerror(e, err, errlen); return -1; }
        src = c->swfrm;
    }
    // The device's frame carries the colors; its copy in memory may not.
    int bt709 = cd_bt709(frm);
    int full = frm->color_range == AVCOL_RANGE_JPEG;
    if (!c->sws || c->swsFormat != src->format || c->swsBT709 != bt709 || c->swsFull != full) {
        if (c->sws) sws_freeContext(c->sws);
        c->sws = sws_getContext(src->width, src->height, src->format,
            src->width, src->height, AV_PIX_FMT_RGBA, SWS_BILINEAR, NULL, NULL, NULL);
        c->swsFormat = src->format;
        if (!c->sws) { snprintf(err, errlen, "cannot convert"); return -1; }
        // swscale takes BT.601 for everything unless told; the J formats
        // are full range whatever the frame says.
        const AVPixFmtDescriptor *pd = av_pix_fmt_desc_get(src->format);
        if (pd && !(pd->flags & AV_PIX_FMT_FLAG_RGB)) {
            int srcFull = full || src->format == AV_PIX_FMT_YUVJ420P || src->format == AV_PIX_FMT_YUVJ422P ||
                src->format == AV_PIX_FMT_YUVJ444P;
            sws_setColorspaceDetails(c->sws, sws_getCoefficients(bt709 ? SWS_CS_ITU709 : SWS_CS_ITU601), srcFull,
                sws_getCoefficients(SWS_CS_DEFAULT), 1, 0, 1 << 16, 1 << 16);
        }
        c->swsBT709 = bt709;
        c->swsFull = full;
    }
    uint8_t *d[4] = { dst, NULL, NULL, NULL };
    int ds[4] = { src->width * 4, 0, 0, 0 };
    sws_scale(c->sws, (const uint8_t * const *)src->data, src->linesize, 0, src->height, d, ds);
    return 0;
}

// cd_next decodes the next frame at or after minMs into dst, decoding and
// dropping the frames before it without converting them, as an accurate
// seek does. With keep, on the zero-copy path, the frame stays on the
// device for cd_present instead. 1 = frame (ptsMs set), 0 = EOF, -2 = the
// device could not hand its frame over (err set), -1 = error (err set).
static int cd_next(cd_t *c, uint8_t *dst, int keep, int64_t *ptsMs, int64_t minMs, char *err, int errlen) {
    for (;;) {
        if (!c->draining) {
            int r = av_read_frame(c->fc, c->pkt);
            if (r < 0) {
                avcodec_send_packet(c->cc, NULL);
                c->draining = 1;
            } else {
                if (c->pkt->stream_index == c->stream) {
                    int s = avcodec_send_packet(c->cc, c->pkt);
                    av_packet_unref(c->pkt);
                    if (s < 0 && s != AVERROR(EAGAIN)) { av_strerror(s, err, errlen); return -1; }
                } else if (c->pkt->stream_index == c->subStream && c->sc) {
                    cd_decode_sub(c, c->pkt);
                    av_packet_unref(c->pkt);
                } else {
                    av_packet_unref(c->pkt);
                }
            }
        }
        int r = avcodec_receive_frame(c->cc, c->frm);
        if (r == 0) {
            AVStream *st = c->fc->streams[c->stream];
            int64_t ts = c->frm->best_effort_timestamp;
            if (ts == AV_NOPTS_VALUE) ts = c->frm->pts;
            int64_t ms = 0;
            if (ts != AV_NOPTS_VALUE) ms = av_rescale_q(ts, st->time_base, (AVRational){1, 1000});
            if (ms < minMs) { av_frame_unref(c->frm); continue; }
            *ptsMs = ms;
            if (keep && c->zc) {
                av_frame_unref(c->held);
                av_frame_move_ref(c->held, c->frm);
                return 1;
            }
            if (dst && cd_to_rgba(c, c->frm, dst, err, errlen) < 0) {
                av_frame_unref(c->frm);
                return -2;
            }
            av_frame_unref(c->frm);
            return 1;
        }
        if (r == AVERROR_EOF) return 0;
        if (r == AVERROR(EAGAIN)) {
            if (c->draining) return 0;
            continue;
        }
        av_strerror(r, err, errlen);
        return -1;
    }
}

// cd_prime_subs decodes the subtitles that show at ms, starting 15 seconds
// before it: the packets of a line that began earlier than the picture's
// keyframe would otherwise never be decoded, and stepping into the middle
// of a line would show nothing.
static void cd_prime_subs(cd_t *c, int64_t ms) {
    if (!c->sc || c->subStream < 0) return;
    AVStream *st = c->fc->streams[c->subStream];
    int64_t back = ms - 15000;
    if (back < 0) back = 0;
    int64_t ts = av_rescale_q(back, (AVRational){1, 1000}, st->time_base);
    if (av_seek_frame(c->fc, c->subStream, ts, AVSEEK_FLAG_BACKWARD) < 0) return;
    avcodec_flush_buffers(c->sc);
    AVPacket *pkt = av_packet_alloc();
    if (!pkt) return;
    while (av_read_frame(c->fc, pkt) >= 0) {
        AVStream *ps = c->fc->streams[pkt->stream_index];
        int64_t pms = 0;
        if (pkt->pts != AV_NOPTS_VALUE) pms = av_rescale_q(pkt->pts, ps->time_base, (AVRational){1, 1000});
        if (pkt->stream_index == c->subStream) cd_decode_sub(c, pkt);
        av_packet_unref(pkt);
        if (pms > ms + 1000) break;
    }
    av_packet_free(&pkt);
}

static int cd_seek(cd_t *c, int64_t ms) {
    cd_clear_subs(c);
    if (c->sc) cd_prime_subs(c, ms);
    AVStream *st = c->fc->streams[c->stream];
    int64_t ts = av_rescale_q(ms, (AVRational){1, 1000}, st->time_base);
    int e = av_seek_frame(c->fc, c->stream, ts, AVSEEK_FLAG_BACKWARD);
    if (e < 0) return e;
    avcodec_flush_buffers(c->cc);
    if (c->sc) avcodec_flush_buffers(c->sc);
    c->draining = 0;
    return 0;
}
static int cd_has_subs(cd_t *c) { return c->sc != NULL; }
static int cd_hw(cd_t *c) { return c->hw; }
static int cd_sub_codec(cd_t *c) { return c->subStream >= 0 ? (int)c->fc->streams[c->subStream]->codecpar->codec_id : -1; }
static int cd_sub_err(cd_t *c) { return c->subStream >= 0 ? c->subErr : -1; }
static int cd_sub_width(cd_t *c) { return c->subStream >= 0 ? c->fc->streams[c->subStream]->codecpar->width : 0; }
static int cd_sub_height(cd_t *c) { return c->subStream >= 0 ? c->fc->streams[c->subStream]->codecpar->height : 0; }
static int cd_sub_count(cd_t *c) { return c->subCount; }
static int64_t cd_sub_start(cd_t *c, int i) { return c->subStart[i]; }
static int64_t cd_sub_end(cd_t *c, int i) { return c->subEnd[i]; }
static int cd_sub_is_ass(cd_t *c, int i) { return c->subASS[i]; }
static const char *cd_sub_text(cd_t *c, int i) { return c->subText[i]; }
static const unsigned char *cd_sub_pix(cd_t *c, int i) { return c->subPix[i]; }
static int cd_sub_w(cd_t *c, int i) { return c->subW[i]; }
static int cd_sub_h(cd_t *c, int i) { return c->subH[i]; }
static int cd_sub_x(cd_t *c, int i) { return c->subX[i]; }
static int cd_sub_y(cd_t *c, int i) { return c->subY[i]; }
static const char *cd_sub_header(cd_t *c, int *len) {
    if (!c->sc || !c->sc->subtitle_header) { *len = 0; return NULL; }
    *len = c->sc->subtitle_header_size;
    return (const char *)c->sc->subtitle_header;
}
static void cd_sub_take(cd_t *c, int n) {
    if (n <= 0) return;
    if (n > c->subCount) n = c->subCount;
    for (int i = 0; i < n; i++) { free(c->subText[i]); c->subText[i] = NULL; free(c->subPix[i]); c->subPix[i] = NULL; }
    memmove(c->subText, c->subText + n, sizeof(char *) * (c->subCount - n));
    memmove(c->subPix, c->subPix + n, sizeof(unsigned char *) * (c->subCount - n));
    memmove(c->subW, c->subW + n, sizeof(int) * (c->subCount - n));
    memmove(c->subH, c->subH + n, sizeof(int) * (c->subCount - n));
    memmove(c->subX, c->subX + n, sizeof(int) * (c->subCount - n));
    memmove(c->subY, c->subY + n, sizeof(int) * (c->subCount - n));
    memmove(c->subStart, c->subStart + n, sizeof(int64_t) * (c->subCount - n));
    memmove(c->subEnd, c->subEnd + n, sizeof(int64_t) * (c->subCount - n));
    memmove(c->subASS, c->subASS + n, sizeof(int) * (c->subCount - n));
    c->subCount -= n;
}
*/
import "C"

import (
	"errors"
	"fmt"
	"time"
	"unsafe"
)

// Decoder decodes the video track of a file, one frame at a time.
type Decoder struct {
	c    *C.cd_t
	info Info
	// bufs are the two buffers frames are decoded into on the CPU: the
	// one shown, which a renderer may still read from, and the other.
	bufs     [2][]byte
	shown    int // the buffer shown
	into     int // the buffer the frame decoded last is in
	frame    Frame
	errbuf   [256]C.char
	lastPTS  time.Duration // where playback has reached, to resume after a fallback
	resume   time.Duration // where a fallback left the stream: frames before it are stale
	hwFails  int           // frames the device could not hand over since the last one did
	firstOne bool          // no frame decoded yet: the device gets one budget
}

// Open opens path and reads only what it needs to describe the video.
func Open(path string) (*Decoder, Info, error) {
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))

	var c *C.cd_t
	d := &Decoder{}
	wantHW := C.int(0)
	if hwMightBeUsed() {
		wantHW = 1
	}
	if rc := C.cd_open(cpath, wantHW, &c, &d.errbuf[0], C.int(len(d.errbuf))); rc < 0 {
		msg := C.GoString(&d.errbuf[0])
		if msg == "no video stream" {
			return nil, Info{}, ErrNoVideo
		}
		return nil, Info{}, fmt.Errorf("decoder: %s", msg)
	}
	d.c = c
	d.info = Info{
		Width:        int(c.width),
		Height:       int(c.height),
		Duration:     time.Duration(c.durationMs) * time.Millisecond,
		FPS:          float64(c.fps),
		VideoBitRate: int64(c.videoBitRate),
		AudioBitRate: int64(c.audioBitRate),
		HasAudio:     c.hasAudio != 0,
		Frames:       int(c.frameCount),
	}
	for i := range d.bufs {
		d.bufs[i] = make([]byte, d.info.Width*d.info.Height*4)
	}
	if C.cd_hw(c) != 0 {
		d.info.HW = "d3d11va"
		how := "copying pictures back"
		if d.GPU() {
			how = "pictures stay on the GPU"
		}
		Note(fmt.Sprintf("decoding with d3d11va (%dx%d), %s", d.info.Width, d.info.Height, how))
	}
	d.firstOne = true
	return d, d.info, nil
}

// Info returns what Open learned about the video.
func (d *Decoder) Info() Info { return d.info }

// HW reports whether this decoder's pictures come from the device.
func (d *Decoder) HW() bool { return d.c != nil && C.cd_hw(d.c) != 0 }

// SetDevice has the decoder decode on dev, the ID3D11Device a renderer
// draws with, made with video support, so that the pictures never leave
// the GPU: Next keeps each on the device, and Show draws it into Texture,
// which the renderer samples. Call it before the first Open; without it,
// or on a device that cannot decode, pictures come back to memory.
func SetDevice(dev uintptr) {
	if dev != 0 {
		C.cd_set_device(C.uintptr_t(dev))
		hwPreferred = true
	}
}

// GPU reports whether this decoder's pictures stay on the GPU (SetDevice):
// frames then carry no RGBA, and Show draws them into Texture. It turns
// false if playback falls back to the CPU.
func (d *Decoder) GPU() bool { return d.c != nil && C.cd_zc(d.c) != 0 }

// Texture returns the ID3D11Texture2D that Show draws the pictures into,
// of Info's size in BGRA, while GPU reports true.
func (d *Decoder) Texture() uintptr { return uintptr(C.cd_out(d.c)) }

// Next decodes the next frame. It returns ErrEOF at the end. The frame is
// the decoder's until Show: the next call to Next replaces it, but never
// overwrites the frame shown last.
func (d *Decoder) Next() (*Frame, error) {
	return d.decode(-1)
}

// SeekTo moves to t and returns the first frame at or after it, decoding
// and dropping the frames between the keyframe and t.
func (d *Decoder) SeekTo(t time.Duration) (*Frame, error) {
	if rc := C.cd_seek(d.c, C.int64_t(t.Milliseconds())); rc < 0 {
		return nil, fmt.Errorf("decoder: seek failed (%d)", int(rc))
	}
	d.resume = 0
	return d.decode(C.int64_t(t.Milliseconds()))
}

// FrameBefore returns the actual preceding presentation frame, including
// variable-rate video. Scan timestamps without RGBA conversion, then seek
// to the selected frame. At the start, stay on the first frame.
func (d *Decoder) FrameBefore(t time.Duration) (*Frame, error) {
	if err := d.Seek(max(0, t-time.Millisecond)); err != nil {
		return nil, err
	}
	previous := time.Duration(0)
	for {
		var pts C.int64_t
		rc := C.cd_next(d.c, nil, 0, &pts, -1, &d.errbuf[0], C.int(len(d.errbuf)))
		if rc < 0 {
			return nil, fmt.Errorf("decoder: %s", C.GoString(&d.errbuf[0]))
		}
		if rc == 0 || time.Duration(pts)*time.Millisecond >= t {
			break
		}
		previous = time.Duration(pts) * time.Millisecond
	}
	return d.SeekTo(previous)
}

func (d *Decoder) decode(minMs C.int64_t) (*Frame, error) {
	// A fallback seeks back to the keyframe before the frame that was last
	// shown, so the frames between it and there are stale pictures.
	if d.resume > 0 && minMs >= 0 && minMs < C.int64_t(d.resume.Milliseconds()) {
		minMs = C.int64_t(d.resume.Milliseconds())
	} else if d.resume > 0 && minMs < 0 {
		minMs = C.int64_t(d.resume.Milliseconds())
	}
	for {
		start := time.Now()
		var pts C.int64_t
		// Into the buffer not shown, which a renderer may be reading.
		d.into = 1 - d.shown
		buf := d.bufs[d.into]
		rc := C.cd_next(d.c, (*C.uint8_t)(unsafe.Pointer(&buf[0])), C.cd_zc(d.c), &pts, minMs, &d.errbuf[0], C.int(len(d.errbuf)))
		elapsed := time.Since(start)
		if rc == 1 {
			d.firstOne = false
			d.hwFails = 0
			d.frame.RGBA = buf
			if d.GPU() {
				d.frame.RGBA = nil
			}
			d.frame.PTS = time.Duration(pts) * time.Millisecond
			d.lastPTS = d.frame.PTS
			return &d.frame, nil
		}
		if rc == 0 {
			d.firstOne = false
			return nil, ErrEOF
		}
		if d.HW() {
			// A device that hands over nothing, or takes too long over the
			// first picture, is replaced by the CPU at the same place.
			why := C.GoString(&d.errbuf[0])
			if why == "" {
				why = "no frame"
			}
			if rc != -2 {
				d.hwFails = hwTransferFails
			} else {
				d.hwFails++
			}
			if d.hwFails >= hwTransferFails || (d.firstOne && elapsed > firstFrameBudget) {
				if err := d.fallBack(why); err == nil {
					continue
				}
			}
		}
		return nil, fmt.Errorf("decoder: %s", C.GoString(&d.errbuf[0]))
	}
}

// Show makes f, the frame Next returned last, the one shown. On the GPU it
// draws f into Texture; on the CPU it keeps f's bytes until another frame
// is shown. A device that cannot draw f moves the stream to the CPU, which
// decodes it again at the next Next, and Show returns the error.
func (d *Decoder) Show(f *Frame) error {
	if f != &d.frame {
		return errors.New("decoder: not this decoder's frame")
	}
	if !d.GPU() {
		d.shown = d.into
		return nil
	}
	if rc := C.cd_present(d.c, &d.errbuf[0], C.int(len(d.errbuf))); rc < 0 {
		why := C.GoString(&d.errbuf[0])
		d.lastPTS = f.PTS
		if err := d.fallBack(why); err != nil {
			return err
		}
		return fmt.Errorf("decoder: %s", why)
	}
	return nil
}

// Snapshot returns a copy of the frame shown last as RGBA bytes, for the
// CPU to work on; on the GPU it waits for the picture to be copied back.
func (d *Decoder) Snapshot() ([]byte, error) {
	out := make([]byte, d.info.Width*d.info.Height*4)
	if d.GPU() {
		if C.cd_snapshot(d.c, (*C.uint8_t)(unsafe.Pointer(&out[0]))) < 0 {
			return nil, errors.New("decoder: cannot read the picture back")
		}
		return out, nil
	}
	copy(out, d.bufs[d.shown])
	return out, nil
}

// switchCPU moves the stream to the CPU at the frame last shown, so that a
// device that cannot decode this file does not stop the player.
func (d *Decoder) switchCPU() error {
	at := d.lastPTS.Milliseconds()
	if rc := C.cd_switch_cpu(d.c, C.int64_t(at)); rc < 0 {
		return fmt.Errorf("decoder: cannot decode on the CPU (%d)", int(rc))
	}
	d.info.HW = ""
	d.firstOne = false
	d.hwFails = 0
	d.resume = d.lastPTS
	return nil
}

// fallBack moves to the CPU and says why.
func (d *Decoder) fallBack(why string) error {
	if err := d.switchCPU(); err != nil {
		return err
	}
	Note(fmt.Sprintf("falling back to the CPU at %v: %s", d.lastPTS, why))
	return nil
}

// Seek moves to the keyframe at or before t.
func (d *Decoder) Seek(t time.Duration) error {
	if rc := C.cd_seek(d.c, C.int64_t(t.Milliseconds())); rc < 0 {
		return fmt.Errorf("decoder: seek failed (%d)", int(rc))
	}
	d.resume = 0
	return nil
}

// HasSubtitles reports whether the file carries a subtitle track.
func (d *Decoder) HasSubtitles() bool { return C.cd_has_subs(d.c) != 0 }

// SubtitleCodecID returns the codec id of the subtitle track, or -1.
func (d *Decoder) SubtitleCodecID() int { return int(C.cd_sub_codec(d.c)) }

// SubtitleError returns why the subtitle track could not be opened.
func (d *Decoder) SubtitleError() int { return int(C.cd_sub_err(d.c)) }

// SubtitleSize returns the canvas picture subtitles were laid out on, which
// is not always the video's size; zero when unknown.
func (d *Decoder) SubtitleSize() (w, h int) {
	return int(C.cd_sub_width(d.c)), int(C.cd_sub_height(d.c))
}

// SubtitleEvent is one subtitle of a track, and when it shows: either text,
// or a picture at X, Y of the video's frame.
type SubtitleEvent struct {
	Start, End time.Duration
	Text       string
	ASS        bool

	Bitmap     []byte // RGBA, W×H, at X, Y of the video when not nil
	W, H, X, Y int
}

// Subtitles returns the subtitle events decoded since the last call: each
// call to Next or SeekTo decodes the packets of the subtitle track it meets
// on the way.
func (d *Decoder) Subtitles() []SubtitleEvent {
	n := int(C.cd_sub_count(d.c))
	if n == 0 {
		return nil
	}
	out := make([]SubtitleEvent, 0, n)
	for i := 0; i < n; i++ {
		idx := C.int(i)
		ev := SubtitleEvent{
			Start: time.Duration(C.cd_sub_start(d.c, idx)) * time.Millisecond,
			End:   time.Duration(C.cd_sub_end(d.c, idx)) * time.Millisecond,
		}
		switch C.cd_sub_is_ass(d.c, idx) {
		case 2:
			ev.W = int(C.cd_sub_w(d.c, idx))
			ev.H = int(C.cd_sub_h(d.c, idx))
			ev.X = int(C.cd_sub_x(d.c, idx))
			ev.Y = int(C.cd_sub_y(d.c, idx))
			if pix := C.cd_sub_pix(d.c, idx); pix != nil && ev.W > 0 && ev.H > 0 {
				ev.Bitmap = C.GoBytes(unsafe.Pointer(pix), C.int(ev.W*ev.H*4))
			}
		case 1:
			ev.Text = C.GoString(C.cd_sub_text(d.c, idx))
			ev.ASS = true
		default:
			ev.Text = C.GoString(C.cd_sub_text(d.c, idx))
		}
		out = append(out, ev)
	}
	C.cd_sub_take(d.c, C.int(n))
	return out
}

// SubtitleHeader returns the ASS header of the subtitle track, empty when
// the track carries plain text.
func (d *Decoder) SubtitleHeader() string {
	var n C.int
	p := C.cd_sub_header(d.c, &n)
	if p == nil || n <= 0 {
		return ""
	}
	return C.GoStringN(p, n)
}

// Close releases the decoder.
func (d *Decoder) Close() {
	if d.c != nil {
		C.cd_close(d.c)
		d.c = nil
	}
}
