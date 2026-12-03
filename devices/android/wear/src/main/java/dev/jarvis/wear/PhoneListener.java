package dev.jarvis.wear;

import android.util.Log;

import androidx.annotation.NonNull;

import com.google.android.gms.wearable.MessageEvent;
import com.google.android.gms.wearable.WearableListenerService;

import org.json.JSONException;
import org.json.JSONObject;

import java.nio.charset.StandardCharsets;

// The phone's messages: the conversation's state and words (Phone.STATE), also while the
// activity is closed (the tile shows the state).
public class PhoneListener extends WearableListenerService {
    @Override
    public void onMessageReceived(@NonNull MessageEvent event) {
        if (!Phone.STATE.equals(event.getPath())) return;
        try {
            Assistant.update(this, new JSONObject(new String(event.getData(), StandardCharsets.UTF_8)));
        } catch (JSONException e) {
            Log.w(Phone.TAG, "bad state: " + e);
        }
    }
}
