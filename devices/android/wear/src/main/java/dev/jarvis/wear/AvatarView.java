package dev.jarvis.wear;

import android.content.Context;
import android.graphics.Canvas;
import android.graphics.Matrix;
import android.graphics.Paint;
import android.graphics.RadialGradient;
import android.graphics.RectF;
import android.graphics.Shader;
import android.os.SystemClock;
import android.view.View;

// The avatar on the watch, in the style of the phone's button (shared/assets/jarvis.js
// talkButton, jarvis.css .talk-button): a small arc reactor that breathes amber at rest, sends
// turquoise waves while it listens, spins purple while Jarvis thinks and pulses with his voice
// while he speaks. Drawn for a round screen, centred.
public class AvatarView extends View {
    private final Paint ring = new Paint(Paint.ANTI_ALIAS_FLAG), arc = new Paint(Paint.ANTI_ALIAS_FLAG),
            core = new Paint(Paint.ANTI_ALIAS_FLAG), glow = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final RectF box = new RectF();
    private final Matrix matrix = new Matrix();
    // the glow's and the core's gradients, of radius 1 at the origin: placed by their local
    // matrix in each frame, made anew only when the state's colour changes
    private Shader glowShader, coreShader;
    private String state = Assistant.IDLE;
    private float spin;
    private long last;

    public AvatarView(Context ctx) {
        super(ctx);
        ring.setStyle(Paint.Style.STROKE);
        arc.setStyle(Paint.Style.STROKE);
        arc.setStrokeCap(Paint.Cap.ROUND);
        shaders();
    }

    void setState(String s) {
        if (s.equals(state)) return;
        state = s;
        shaders();
        invalidate();
    }

    private void shaders() {
        int col = color(state);
        glowShader = new RadialGradient(0, 0, 1, new int[]{alpha(col, 0.42f), alpha(col, 0.12f), alpha(col, 0)},
                new float[]{0, 0.42f, 1}, Shader.TileMode.CLAMP);
        coreShader = new RadialGradient(0, 0, 1, new int[]{0xFFFFFFFF, col, alpha(col, 0)},
                new float[]{0, 0.55f, 1}, Shader.TileMode.CLAMP);
        glow.setShader(glowShader);
        core.setShader(coreShader);
    }

    private void place(Shader s, float cx, float cy, float radius) {
        matrix.setScale(radius, radius);
        matrix.postTranslate(cx, cy);
        s.setLocalMatrix(matrix);
    }

    // color: the state's colour (jarvis.css: amber, turquoise, purple, pale turquoise).
    static int color(String state) {
        switch (state) {
            case Assistant.LISTENING:
                return 0xFF00D2E6;
            case Assistant.THINKING:
                return 0xFFA070FF;
            case Assistant.SPEAKING:
                return 0xFF9FEEF5;
            case Assistant.ERROR:
                return 0xFFFF5A4F;
            default:
                return 0xFFFF9A1F;
        }
    }

    private static int alpha(int color, float a) {
        return (Math.round(Math.max(0, Math.min(1, a)) * 255) << 24) | (color & 0xFFFFFF);
    }

    @Override
    protected void onDraw(Canvas c) {
        long now = SystemClock.uptimeMillis();
        float dt = last == 0 ? 0 : Math.min(0.1f, (now - last) / 1000f);
        last = now;
        float t = now / 1000f;
        int col = color(state);
        float cx = getWidth() / 2f, cy = getHeight() / 2f, r = Math.min(cx, cy) * 0.62f;
        boolean listening = Assistant.LISTENING.equals(state), thinking = Assistant.THINKING.equals(state),
                speaking = Assistant.SPEAKING.equals(state);
        // no audio on the watch: speech is drawn as a lively pulse of its own
        float level = speaking ? 0.35f + 0.3f * Math.abs((float) Math.sin(t * 7.3) * (float) Math.sin(t * 2.9))
                : listening ? 0.2f + 0.1f * Math.abs((float) Math.sin(t * 4.1)) : 0f;
        // breathing at rest, the voice while it listens or speaks
        float breath = 0.5f + 0.5f * (float) Math.sin(t * 2 * Math.PI / (thinking ? 1.2 : 3.2));
        float pulse = listening || speaking ? Math.max(level, 0.15f * breath) : 0.25f * breath;

        // the glow behind it
        float g = r * (1.55f + 0.25f * pulse);
        place(glowShader, cx, cy, g);
        glow.setAlpha(Math.round(255 * (0.6f + 0.4f * breath)));
        c.drawCircle(cx, cy, g, glow);

        // the waves while it listens
        if (listening) {
            ring.setStrokeWidth(r * 0.03f);
            for (int i = 0; i < 2; i++) {
                float p = (t / 1.6f + i * 0.5f) % 1f;
                ring.setColor(alpha(col, (1 - p) * 0.6f));
                c.drawCircle(cx, cy, r * (0.9f + 0.7f * p), ring);
            }
        }

        // the ring and its orbits, faster while he thinks
        ring.setStrokeWidth(r * 0.035f);
        ring.setColor(alpha(col, 0.45f));
        c.drawCircle(cx, cy, r, ring);
        spin = (spin + dt * (thinking ? 420 : listening ? 150 : speaking ? 110 : 45)) % 360;
        arc.setColor(col);
        arc.setStrokeWidth(r * 0.08f);
        box.set(cx - r, cy - r, cx + r, cy + r);
        c.drawArc(box, spin, thinking ? 110 : 70, false, arc);
        c.drawArc(box, spin + 180, thinking ? 110 : 70, false, arc);
        float r2 = r * 0.74f;
        arc.setStrokeWidth(r * 0.05f);
        arc.setColor(alpha(col, 0.8f));
        box.set(cx - r2, cy - r2, cx + r2, cy + r2);
        c.drawArc(box, -spin * 1.4f, 50, false, arc);
        c.drawArc(box, -spin * 1.4f + 120, 50, false, arc);
        c.drawArc(box, -spin * 1.4f + 240, 50, false, arc);

        // the core, swelling with the voice
        float cr = r * (0.3f + 0.12f * pulse);
        place(coreShader, cx, cy, cr);
        c.drawCircle(cx, cy, cr, core);

        if (isShown()) postInvalidateOnAnimation();
    }
}
