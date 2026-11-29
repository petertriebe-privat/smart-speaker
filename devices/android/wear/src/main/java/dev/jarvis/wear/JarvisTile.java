package dev.jarvis.wear;

import androidx.annotation.NonNull;
import androidx.concurrent.futures.CallbackToFutureAdapter;
import androidx.wear.protolayout.ActionBuilders;
import androidx.wear.protolayout.ColorBuilders;
import androidx.wear.protolayout.DimensionBuilders;
import androidx.wear.protolayout.LayoutElementBuilders;
import androidx.wear.protolayout.ModifiersBuilders;
import androidx.wear.protolayout.ResourceBuilders;
import androidx.wear.protolayout.TimelineBuilders;
import androidx.wear.protolayout.TypeBuilders;
import androidx.wear.protolayout.expression.AnimationParameterBuilders;
import androidx.wear.protolayout.expression.DynamicBuilders;
import androidx.wear.protolayout.expression.VersionBuilders;
import androidx.wear.tiles.RequestBuilders;
import androidx.wear.tiles.TileBuilders;
import androidx.wear.tiles.TileService;

import com.google.common.util.concurrent.ListenableFuture;

import static androidx.wear.protolayout.DimensionBuilders.dp;
import static androidx.wear.protolayout.DimensionBuilders.expand;
import static androidx.wear.protolayout.DimensionBuilders.sp;

// The assistant's tile: his avatar as on the phone's button, animated by the tile renderer
// itself (ProtoLayout's dynamic values: no frames from the app). Two orbits turn around the ring
// (faster while he thinks), the core breathes in his state's colour; on renderers with schema
// 1.400 (transformations) it also swells. A tap opens TalkActivity, which starts the conversation
// at once or ends the one that runs. The phone's state messages redraw the tile (Assistant.set
// asks for it); the renderer may hold such requests back, so the activity is the live view.
public class JarvisTile extends TileService {
    private static final String RESOURCES = "1";

    @NonNull
    @Override
    protected ListenableFuture<TileBuilders.Tile> onTileRequest(@NonNull RequestBuilders.TileRequest request) {
        VersionBuilders.VersionInfo v = request.getDeviceConfiguration().getRendererSchemaVersion();
        boolean transforms = v.getMajor() > 1 || v.getMajor() == 1 && v.getMinor() >= 400;
        TileBuilders.Tile tile = new TileBuilders.Tile.Builder()
                .setResourcesVersion(RESOURCES)
                .setTileTimeline(TimelineBuilders.Timeline.fromLayoutElement(layout(Assistant.state(this), transforms)))
                .build();
        return CallbackToFutureAdapter.getFuture(c -> c.set(tile));
    }

    @NonNull
    @Override
    protected ListenableFuture<ResourceBuilders.Resources> onTileResourcesRequest(@NonNull RequestBuilders.ResourcesRequest request) {
        ResourceBuilders.Resources r = new ResourceBuilders.Resources.Builder().setVersion(RESOURCES).build();
        return CallbackToFutureAdapter.getFuture(c -> c.set(r));
    }

    private LayoutElementBuilders.LayoutElement layout(String state, boolean transforms) {
        int col = AvatarView.color(state);
        boolean thinking = Assistant.THINKING.equals(state);
        String name = Assistant.name(this);
        String hint;
        switch (state) {
            case Assistant.STARTING:
                hint = getString(R.string.state_starting);
                break;
            case Assistant.LISTENING:
                hint = getString(R.string.state_listening);
                break;
            case Assistant.THINKING:
                hint = getString(R.string.state_thinking);
                break;
            case Assistant.SPEAKING:
                hint = getString(R.string.tile_speaking);
                break;
            default:
                hint = getString(R.string.tile_hint);
                break;
        }

        // the avatar: the ring, two orbits turning opposite ways, the breathing core
        LayoutElementBuilders.Box.Builder avatar = new LayoutElementBuilders.Box.Builder()
                .setWidth(dp(96)).setHeight(dp(96))
                .addContent(arc(96, 360, 2, alpha(col, 0.45f), null))
                .addContent(arc(96, 70, 5, col, turn(0, 360, thinking ? 1100 : 7000)))
                .addContent(arc(96, 70, 5, col, turn(180, 540, thinking ? 1100 : 7000)))
                .addContent(arc(72, 50, 3, alpha(col, 0.8f), turn(360, 0, thinking ? 1600 : 9000)))
                .addContent(core(col, thinking, transforms));

        LayoutElementBuilders.Column column = new LayoutElementBuilders.Column.Builder()
                .setHorizontalAlignment(LayoutElementBuilders.HORIZONTAL_ALIGN_CENTER)
                .addContent(avatar.build())
                .addContent(new LayoutElementBuilders.Spacer.Builder().setHeight(dp(8)).build())
                .addContent(text(name, 16, col, true))
                .addContent(text(hint, 12, 0xFFBDBDBD, false))
                .build();

        ModifiersBuilders.Clickable talk = new ModifiersBuilders.Clickable.Builder()
                .setId("talk")
                .setOnClick(new ActionBuilders.LaunchAction.Builder()
                        .setAndroidActivity(new ActionBuilders.AndroidActivity.Builder()
                                .setPackageName(getPackageName())
                                .setClassName(TalkActivity.class.getName())
                                .build())
                        .build())
                .build();
        return new LayoutElementBuilders.Box.Builder()
                .setWidth(expand()).setHeight(expand())
                .setModifiers(new ModifiersBuilders.Modifiers.Builder()
                        .setClickable(talk)
                        .setSemantics(new ModifiersBuilders.Semantics.Builder()
                                .setContentDescription(getString(R.string.tile_description, name)).build())
                        .build())
                .addContent(column)
                .build();
    }

    // turn: an angle running from one value to another, again and again (linear).
    private static DynamicBuilders.DynamicFloat turn(float from, float to, long ms) {
        return DynamicBuilders.DynamicFloat.animate(from, to, new AnimationParameterBuilders.AnimationSpec.Builder()
                .setAnimationParameters(new AnimationParameterBuilders.AnimationParameters.Builder()
                        .setDurationMillis(ms)
                        .setEasing(AnimationParameterBuilders.Easing.cubicBezier(0, 0, 1, 1))
                        .build())
                .setRepeatable(AnimationParameterBuilders.Repeatable.INFINITE_REPEATABLE_WITH_RESTART)
                .build());
    }

    // breathe: from one value to another and back, again and again (eased).
    private static AnimationParameterBuilders.AnimationSpec breathe(long ms) {
        return new AnimationParameterBuilders.AnimationSpec.Builder()
                .setAnimationParameters(new AnimationParameterBuilders.AnimationParameters.Builder()
                        .setDurationMillis(ms)
                        .setEasing(AnimationParameterBuilders.Easing.FAST_OUT_SLOW_IN_EASING)
                        .build())
                .setRepeatable(AnimationParameterBuilders.Repeatable.INFINITE_REPEATABLE_WITH_REVERSE)
                .build();
    }

    // arc: a circle of the given size with a line of length degrees; anchor turns it (null: still).
    private static LayoutElementBuilders.LayoutElement arc(float size, float length, float thick, int color,
                                                           DynamicBuilders.DynamicFloat anchor) {
        DimensionBuilders.DegreesProp.Builder angle = new DimensionBuilders.DegreesProp.Builder(0);
        if (anchor != null) angle.setDynamicValue(anchor);
        LayoutElementBuilders.Arc a = new LayoutElementBuilders.Arc.Builder()
                .setAnchorAngle(angle.build())
                .setAnchorType(LayoutElementBuilders.ARC_ANCHOR_START)
                .addContent(new LayoutElementBuilders.ArcLine.Builder()
                        .setLength(DimensionBuilders.degrees(length))
                        .setThickness(dp(thick))
                        .setColor(ColorBuilders.argb(color))
                        .setStrokeCap(LayoutElementBuilders.STROKE_CAP_ROUND)
                        .build())
                .build();
        return new LayoutElementBuilders.Box.Builder().setWidth(dp(size)).setHeight(dp(size)).addContent(a).build();
    }

    private static LayoutElementBuilders.LayoutElement core(int col, boolean thinking, boolean transforms) {
        long ms = thinking ? 600 : 1600;
        ColorBuilders.ColorProp color = new ColorBuilders.ColorProp.Builder(col)
                .setDynamicValue(DynamicBuilders.DynamicColor.animate(alpha(col, 0.55f), col, breathe(ms)))
                .build();
        ModifiersBuilders.Modifiers.Builder m = new ModifiersBuilders.Modifiers.Builder()
                .setBackground(new ModifiersBuilders.Background.Builder()
                        .setColor(color)
                        .setCorner(new ModifiersBuilders.Corner.Builder().setRadius(dp(15)).build())
                        .build());
        if (transforms) {
            TypeBuilders.FloatProp scale = new TypeBuilders.FloatProp.Builder(1)
                    .setDynamicValue(DynamicBuilders.DynamicFloat.animate(0.82f, 1.12f, breathe(ms)))
                    .build();
            m.setTransformation(new ModifiersBuilders.Transformation.Builder().setScaleX(scale).setScaleY(scale).build());
        }
        return new LayoutElementBuilders.Box.Builder().setWidth(dp(30)).setHeight(dp(30)).setModifiers(m.build()).build();
    }

    private static LayoutElementBuilders.LayoutElement text(String s, float size, int color, boolean bold) {
        return new LayoutElementBuilders.Text.Builder()
                .setText(s)
                .setMaxLines(1)
                .setFontStyle(new LayoutElementBuilders.FontStyle.Builder()
                        .setSize(sp(size))
                        .setColor(ColorBuilders.argb(color))
                        .setWeight(bold ? LayoutElementBuilders.FONT_WEIGHT_BOLD : LayoutElementBuilders.FONT_WEIGHT_NORMAL)
                        .build())
                .build();
    }

    private static int alpha(int color, float a) {
        return (Math.round(a * 255) << 24) | (color & 0xFFFFFF);
    }
}
