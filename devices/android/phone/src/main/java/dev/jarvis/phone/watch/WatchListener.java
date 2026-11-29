package dev.jarvis.phone.watch;

import androidx.annotation.NonNull;

import com.google.android.gms.wearable.MessageEvent;
import com.google.android.gms.wearable.WearableListenerService;

// The watch's messages (devices/android/wear): "start" and "end" of a conversation, delivered by
// Google Play services even while the app is not running. Its callbacks run on a thread of their
// own, so the link may wait for the Data Layer there.
public class WatchListener extends WearableListenerService {
    @Override
    public void onMessageReceived(@NonNull MessageEvent event) {
        WatchLink.get(this).message(event.getPath(), event.getSourceNodeId());
    }
}
