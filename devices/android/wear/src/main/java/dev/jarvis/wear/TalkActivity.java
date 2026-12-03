package dev.jarvis.wear;

import android.app.Activity;
import android.content.Intent;
import android.graphics.Color;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.VibrationEffect;
import android.os.Vibrator;
import android.text.TextUtils;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.WindowManager;
import android.widget.FrameLayout;
import android.widget.TextView;

// The tile's and the complication's tap: a conversation starts at once (the phone runs it as its
// own button does), the avatar shows its state and words; a tap on the screen, the tile or the
// complication again ends it. The watch is the phone's remote: the conversation is heard in the
// car, on a headset or on the phone itself, as the phone decides. When it is over its last answer
// stays a few seconds, then the activity closes.
public class TalkActivity extends Activity {
    private static final long NO_ANSWER_MS = 12000, LINGER_MS = 5000, ERROR_MS = 3500;

    private final Handler main = new Handler(Looper.getMainLooper());
    private AvatarView avatar;
    private TextView label, words;
    private boolean began; // the phone reported the conversation up
    private final Runnable changed = () -> main.post(this::show);

    @Override
    protected void onCreate(Bundle saved) {
        super.onCreate(saved);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        FrameLayout root = new FrameLayout(this);
        root.setBackgroundColor(Color.BLACK);
        avatar = new AvatarView(this);
        root.addView(avatar, new FrameLayout.LayoutParams(FrameLayout.LayoutParams.MATCH_PARENT,
                FrameLayout.LayoutParams.MATCH_PARENT));
        label = text(15, true);
        FrameLayout.LayoutParams top = new FrameLayout.LayoutParams(FrameLayout.LayoutParams.MATCH_PARENT,
                FrameLayout.LayoutParams.WRAP_CONTENT, Gravity.TOP);
        top.topMargin = dp(22);
        root.addView(label, top);
        words = text(13, false);
        words.setMaxLines(3);
        words.setEllipsize(TextUtils.TruncateAt.START); // the newest words of a long answer
        FrameLayout.LayoutParams bottom = new FrameLayout.LayoutParams(FrameLayout.LayoutParams.MATCH_PARENT,
                FrameLayout.LayoutParams.WRAP_CONTENT, Gravity.BOTTOM);
        bottom.bottomMargin = dp(20);
        bottom.leftMargin = bottom.rightMargin = dp(28); // inside the round screen
        root.addView(words, bottom);
        root.setOnClickListener(v -> {
            if (Assistant.active(this)) stop();
            else finish();
        });
        setContentView(root);
        Assistant.listen(changed);
        toggle();
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        toggle(); // the tile or the complication again
    }

    private TextView text(int sp, boolean bold) {
        TextView t = new TextView(this);
        t.setTextColor(0xFFE8E8E8);
        t.setTextSize(TypedValue.COMPLEX_UNIT_SP, sp);
        t.setGravity(Gravity.CENTER_HORIZONTAL);
        if (bold) t.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
        return t;
    }

    private int dp(int v) {
        return Math.round(v * getResources().getDisplayMetrics().density);
    }

    // toggle: a tap starts a conversation, or ends the one that runs.
    private void toggle() {
        if (Assistant.active(this)) {
            stop();
            return;
        }
        tick();
        began = false;
        Assistant.set(this, Assistant.STARTING);
        Phone.send(this, Phone.START, () -> main.post(() -> Assistant.fail(this, "phone")));
        main.removeCallbacks(noAnswer);
        main.postDelayed(noAnswer, NO_ANSWER_MS);
        show();
    }

    private final Runnable noAnswer = () -> {
        if (Assistant.STARTING.equals(Assistant.state)) Assistant.fail(this, "phone");
    };

    private void stop() {
        tick();
        Phone.send(this, Phone.END, null);
        Assistant.set(this, Assistant.IDLE);
        finish();
    }

    private void tick() {
        Vibrator v = getSystemService(Vibrator.class);
        if (v != null && v.hasVibrator()) v.vibrate(VibrationEffect.createPredefined(VibrationEffect.EFFECT_TICK));
    }

    // show: the state and words as the phone last said them.
    private void show() {
        if (isFinishing()) return;
        String s = Assistant.state;
        avatar.setState(s);
        String name = Assistant.name(this);
        switch (s) {
            case Assistant.STARTING:
                label.setText(R.string.state_starting);
                break;
            case Assistant.LISTENING:
                label.setText(R.string.state_listening);
                break;
            case Assistant.THINKING:
                label.setText(R.string.state_thinking);
                break;
            case Assistant.SPEAKING:
                label.setText(name);
                break;
            case Assistant.ERROR:
                label.setText(R.string.state_error);
                break;
            default:
                label.setText(R.string.state_idle);
                break;
        }
        if (Assistant.ERROR.equals(s)) {
            words.setText(error(name));
            main.removeCallbacks(closing);
            main.postDelayed(closing, ERROR_MS);
            return;
        }
        String said = Assistant.SPEAKING.equals(s) || Assistant.IDLE.equals(s) ? Assistant.jarvis : Assistant.user;
        if (!said.isEmpty()) words.setText(said);
        else if (Assistant.STARTING.equals(s)) words.setText(route());
        if (Assistant.LISTENING.equals(s) || Assistant.THINKING.equals(s) || Assistant.SPEAKING.equals(s)) {
            if (!began) words.setText(route());
            began = true;
            main.removeCallbacks(noAnswer);
            main.removeCallbacks(closing);
        } else if (Assistant.IDLE.equals(s) && began) {
            main.removeCallbacks(closing);
            main.postDelayed(closing, LINGER_MS); // the last answer stays a moment
        }
    }

    private final Runnable closing = () -> {
        if (!Assistant.active(this)) finish();
    };

    private String route() {
        switch (Assistant.route) {
            case "car":
                return getString(R.string.route_car);
            case "headset":
                return getString(R.string.route_headset);
            case "phone":
                return getString(R.string.route_phone);
            default:
                return "";
        }
    }

    private String error(String name) {
        switch (Assistant.error) {
            case "app":
                return getString(R.string.error_app, name);
            case "core":
                return getString(R.string.error_core, name);
            default:
                return getString(R.string.error_phone);
        }
    }

    @Override
    protected void onDestroy() {
        main.removeCallbacksAndMessages(null);
        Assistant.unlisten(changed);
        if (Assistant.ERROR.equals(Assistant.state)) Assistant.set(this, Assistant.IDLE);
        super.onDestroy();
    }
}
