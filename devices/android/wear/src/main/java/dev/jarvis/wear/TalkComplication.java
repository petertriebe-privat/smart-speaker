package dev.jarvis.wear;

import android.app.PendingIntent;
import android.content.Intent;
import android.graphics.drawable.Icon;
import android.os.RemoteException;
import android.util.Log;

import androidx.annotation.NonNull;
import androidx.annotation.Nullable;
import androidx.wear.watchface.complications.data.ComplicationData;
import androidx.wear.watchface.complications.data.ComplicationText;
import androidx.wear.watchface.complications.data.ComplicationType;
import androidx.wear.watchface.complications.data.MonochromaticImage;
import androidx.wear.watchface.complications.data.MonochromaticImageComplicationData;
import androidx.wear.watchface.complications.data.PlainComplicationText;
import androidx.wear.watchface.complications.data.ShortTextComplicationData;
import androidx.wear.watchface.complications.data.SmallImage;
import androidx.wear.watchface.complications.data.SmallImageComplicationData;
import androidx.wear.watchface.complications.data.SmallImageType;
import androidx.wear.watchface.complications.datasource.ComplicationDataSourceService;
import androidx.wear.watchface.complications.datasource.ComplicationRequest;

// The assistant on the watch face: his orb (or his initial) as a complication; a tap does what
// the tile's does (TalkActivity: a conversation starts, or the one that runs ends).
public class TalkComplication extends ComplicationDataSourceService {
    @Override
    public void onComplicationRequest(@NonNull ComplicationRequest request, @NonNull ComplicationRequestListener listener) {
        try {
            listener.onComplicationData(data(request.getComplicationType()));
        } catch (RemoteException e) {
            Log.w(Phone.TAG, "complication: " + e);
        }
    }

    @Nullable
    @Override
    public ComplicationData getPreviewData(@NonNull ComplicationType type) {
        return data(type);
    }

    @Nullable
    private ComplicationData data(ComplicationType type) {
        String name = Assistant.name(this);
        ComplicationText description = new PlainComplicationText.Builder(getString(R.string.tile_description, name)).build();
        Icon icon = Icon.createWithResource(this, R.drawable.ic_jarvis);
        PendingIntent tap = PendingIntent.getActivity(this, 0, new Intent(this, TalkActivity.class),
                PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
        switch (type) {
            case SHORT_TEXT:
                return new ShortTextComplicationData.Builder(
                        new PlainComplicationText.Builder(name.isEmpty() ? "" : name.substring(0, 1)).build(), description)
                        .setMonochromaticImage(new MonochromaticImage.Builder(icon).build())
                        .setTapAction(tap)
                        .build();
            case MONOCHROMATIC_IMAGE:
                return new MonochromaticImageComplicationData.Builder(new MonochromaticImage.Builder(icon).build(), description)
                        .setTapAction(tap)
                        .build();
            case SMALL_IMAGE:
                return new SmallImageComplicationData.Builder(
                        new SmallImage.Builder(Icon.createWithResource(this, R.drawable.ic_jarvis_color), SmallImageType.ICON).build(),
                        description)
                        .setTapAction(tap)
                        .build();
            default:
                return null;
        }
    }
}
