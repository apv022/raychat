package app.raychat;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.Context;
import android.content.Intent;
import android.media.AudioAttributes;
import android.media.RingtoneManager;

import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;

/**
 * Raychat's notifications, all local (no push service of any kind): one per conversation with
 * its newest messages and their text, on the high-importance "Messages" channel; the quiet
 * "Running" one the foreground service must show; and one when Sol stops accepting Raychat.
 * A conversation's notification goes away when it is read, here or on another device.
 *
 * Lock screen: message notifications are VISIBILITY_PRIVATE with a public version that says only
 * "New message", so a locked phone shows neither who wrote nor what. (Android shows the private
 * text once unlocked; a person can still choose "show all content" in Android's settings.)
 *
 * Calls ring on the "Calls" channel (the phone's ringtone, repeating, with vibration) with Decline
 * and Answer buttons, and a full-screen intent: on a locked or sleeping phone the call screen
 * opens over the lock screen, as a phone call's does, showing who calls (so the person can
 * decide) and nothing else of Raychat. The notification itself, on the lock screen, says only
 * "Incoming call". The ring ends when the call is answered, declined or ends anywhere; an
 * unanswered one leaves a "Missed call" notification (private like messages) on its own channel.
 */
final class Notifier {
    static final String MESSAGES = "messages", RUNNING = "running", ACCOUNT = "account", CALLS = "calls", MISSED = "missed";
    static final int RUNNING_ID = 1, ACCOUNT_ID = 2;
    private static final int KEEP = 6;
    private static final Map<String, List<String>> lines = new HashMap<>();
    /** Missed-call notifications by conversation, cleared when it is read. */
    private static final Map<String, Set<String>> missed = new HashMap<>();

    static void channels(Context c) {
        NotificationManager nm = c.getSystemService(NotificationManager.class);
        NotificationChannel m = new NotificationChannel(MESSAGES, "Messages", NotificationManager.IMPORTANCE_HIGH);
        m.setDescription("New messages. The lock screen shows only that a message came, not who sent it or what it says.");
        m.setLockscreenVisibility(Notification.VISIBILITY_PRIVATE);
        NotificationChannel r = new NotificationChannel(RUNNING, "Running in the background", NotificationManager.IMPORTANCE_MIN);
        r.setDescription("Keeps Raychat connected so new messages can notify you. You can hide this one.");
        r.setShowBadge(false);
        NotificationChannel a = new NotificationChannel(ACCOUNT, "Connection to Sol", NotificationManager.IMPORTANCE_DEFAULT);
        NotificationChannel calls = new NotificationChannel(CALLS, "Calls", NotificationManager.IMPORTANCE_HIGH);
        calls.setDescription("Incoming voice and video calls. They ring with your ringtone and can open over the lock screen.");
        calls.setLockscreenVisibility(Notification.VISIBILITY_PRIVATE);
        calls.setSound(RingtoneManager.getDefaultUri(RingtoneManager.TYPE_RINGTONE), new AudioAttributes.Builder()
                .setUsage(AudioAttributes.USAGE_NOTIFICATION_RINGTONE)
                .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION).build());
        calls.enableVibration(true);
        calls.setVibrationPattern(new long[]{0, 900, 700, 900, 700});
        NotificationChannel mc = new NotificationChannel(MISSED, "Missed calls", NotificationManager.IMPORTANCE_DEFAULT);
        mc.setDescription("Calls nobody answered. The lock screen shows only that a call was missed.");
        mc.setLockscreenVisibility(Notification.VISIBILITY_PRIVATE);
        nm.createNotificationChannel(calls);
        nm.createNotificationChannel(mc);
        nm.createNotificationChannel(m);
        nm.createNotificationChannel(r);
        nm.createNotificationChannel(a);
    }

    private static PendingIntent open(Context c, String peer, int code) {
        Intent i = new Intent(c, MainActivity.class).setAction(Intent.ACTION_VIEW)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        if (peer != null) i.putExtra("peer", peer);
        return PendingIntent.getActivity(c, code, i, PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
    }

    private static int idFor(String peer) { return 1000 + (peer.hashCode() & 0xffff); }

    /** The foreground service's notification. */
    static Notification running(Context c) {
        return new Notification.Builder(c, RUNNING)
                .setSmallIcon(R.drawable.ic_notify)
                .setContentTitle("Raychat is listening for messages")
                .setContentIntent(open(c, null, 0))
                .setGroup("running")
                .setOngoing(true)
                .setShowWhen(false)
                .build();
    }

    /** A new message from peer. */
    static synchronized void message(Context c, String peer, String name, String text) {
        List<String> l = lines.get(peer);
        if (l == null) { l = new ArrayList<>(); lines.put(peer, l); }
        l.add(text);
        while (l.size() > KEEP) l.remove(0);
        Notification.Builder b = new Notification.Builder(c, MESSAGES)
                .setSmallIcon(R.drawable.ic_notify)
                .setContentTitle(name)
                .setContentText(text)
                .setCategory(Notification.CATEGORY_MESSAGE)
                .setContentIntent(open(c, peer, idFor(peer)))
                // Own group per conversation: otherwise Android bundles them with the "listening"
                // notification, and tapping the bundle opens the app's list, not the conversation.
                .setGroup("chat." + peer)
                .setAutoCancel(true)
                .setNumber(l.size())
                .setWhen(System.currentTimeMillis())
                .setShowWhen(true)
                .setVisibility(Notification.VISIBILITY_PRIVATE)
                .setPublicVersion(new Notification.Builder(c, MESSAGES)
                        .setSmallIcon(R.drawable.ic_notify)
                        .setContentTitle(l.size() == 1 ? "New message" : l.size() + " new messages")
                        .setContentText("Unlock to read")
                        .setCategory(Notification.CATEGORY_MESSAGE)
                        .setContentIntent(open(c, peer, idFor(peer)))
                        .setWhen(System.currentTimeMillis())
                        .build());
        if (l.size() == 1) {
            b.setStyle(new Notification.BigTextStyle().bigText(text));
        } else {
            Notification.InboxStyle s = new Notification.InboxStyle().setBigContentTitle(name);
            for (String t : l) s.addLine(t);
            b.setStyle(s);
        }
        c.getSystemService(NotificationManager.class).notify(idFor(peer), b.build());
    }

    /** The conversation with peer was read. */
    static synchronized void read(Context c, String peer) {
        lines.remove(peer);
        NotificationManager nm = c.getSystemService(NotificationManager.class);
        nm.cancel(idFor(peer));
        Set<String> ids = missed.remove(peer);
        if (ids != null) for (String id : ids) nm.cancel(callNotifyId(id));
    }

    private static int callNotifyId(String call) { return 100000 + (call.hashCode() & 0xffffff); }

    /** Opens Raychat for a call: act "show" (its screen), "voice" or "video" (answer that way). */
    static Intent callIntent(Context c, String call, String peer, String act) {
        return new Intent(c, MainActivity.class).setAction("app.raychat.CALL." + act)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                .putExtra("call", call).putExtra("call_act", act).putExtra("peer", peer);
    }

    private static PendingIntent callActivity(Context c, String call, String peer, String act, int n) {
        return PendingIntent.getActivity(c, callNotifyId(call) + n, callIntent(c, call, peer, act),
                PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
    }

    /**
     * A call from peer started ringing here. canAnswer is false for a call from another phone
     * (Sol cannot connect two phones yet): it then says to answer on a computer and does not
     * take over the screen.
     */
    static void call(Context c, String call, String peer, String name, boolean video, boolean canAnswer) {
        String what = video ? "Incoming video call" : "Incoming voice call";
        PendingIntent decline = PendingIntent.getBroadcast(c, callNotifyId(call),
                new Intent(c, CallReceiver.class).setAction(CallReceiver.DECLINE).putExtra("call", call),
                PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
        PendingIntent show = callActivity(c, call, peer, "show", 1);
        Notification.Builder b = new Notification.Builder(c, CALLS)
                .setSmallIcon(R.drawable.ic_notify)
                .setContentTitle(name)
                .setContentText(canAnswer ? what : what + ". Answer it on your computer.")
                .setCategory(Notification.CATEGORY_CALL)
                .setContentIntent(show)
                .setOngoing(true)
                .setAutoCancel(false)
                .setWhen(System.currentTimeMillis())
                .setShowWhen(true)
                // A backstop: the backend says when the ring ends, but a phone that slept through
                // it must not ring on.
                .setTimeoutAfter(70_000)
                .setVisibility(Notification.VISIBILITY_PRIVATE)
                .setPublicVersion(new Notification.Builder(c, CALLS)
                        .setSmallIcon(R.drawable.ic_notify)
                        .setContentTitle("Incoming call")
                        .setContentText("Unlock to see who is calling")
                        .setCategory(Notification.CATEGORY_CALL)
                        .build())
                .addAction(new Notification.Action.Builder(null, "Decline", decline).build());
        if (canAnswer) {
            b.setFullScreenIntent(show, true);
            if (video) b.addAction(new Notification.Action.Builder(null, "Voice only", callActivity(c, call, peer, "voice", 2)).build());
            b.addAction(new Notification.Action.Builder(null, "Answer", callActivity(c, call, peer, video ? "video" : "voice", 3)).build());
        }
        Notification n = b.build();
        n.flags |= Notification.FLAG_INSISTENT; // the ringtone repeats until the ring ends
        c.getSystemService(NotificationManager.class).notify(callNotifyId(call), n);
    }

    /** The ring stopped (answered, declined or ended, on any device); a missed call leaves its own notice. */
    static synchronized void callGone(Context c, String call, String peer, String name, boolean video, boolean wasMissed) {
        NotificationManager nm = c.getSystemService(NotificationManager.class);
        nm.cancel(callNotifyId(call));
        if (!wasMissed) return;
        Set<String> ids = missed.get(peer);
        if (ids == null) { ids = new HashSet<>(); missed.put(peer, ids); }
        ids.add(call);
        Notification n = new Notification.Builder(c, MISSED)
                .setSmallIcon(R.drawable.ic_notify)
                .setContentTitle(video ? "Missed video call" : "Missed voice call")
                .setContentText(name)
                .setCategory(Notification.CATEGORY_MISSED_CALL)
                .setContentIntent(open(c, peer, callNotifyId(call)))
                .setGroup("chat." + peer)
                .setAutoCancel(true)
                .setWhen(System.currentTimeMillis())
                .setShowWhen(true)
                .setVisibility(Notification.VISIBILITY_PRIVATE)
                .setPublicVersion(new Notification.Builder(c, MISSED)
                        .setSmallIcon(R.drawable.ic_notify)
                        .setContentTitle("Missed call")
                        .setContentText("Unlock to see who called")
                        .setCategory(Notification.CATEGORY_MISSED_CALL)
                        .build())
                .build();
        nm.notify(callNotifyId(call), n);
    }

    /** Stops a ring at once (its Decline was pressed); the backend's word follows. */
    static void stopRing(Context c, String call) {
        c.getSystemService(NotificationManager.class).cancel(callNotifyId(call));
    }

    /** Sol refused the token: say so, since nothing will notify until Raychat connects again. */
    static void disconnected(Context c) {
        Notification n = new Notification.Builder(c, ACCOUNT)
                .setSmallIcon(R.drawable.ic_notify)
                .setContentTitle("Raychat is disconnected from Sol")
                .setContentText("Open Raychat and connect again to get messages.")
                .setContentIntent(open(c, null, 1))
                .setAutoCancel(true)
                .build();
        c.getSystemService(NotificationManager.class).notify(ACCOUNT_ID, n);
    }
}
