package app.raychat;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.Context;
import android.content.Intent;

import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;

/**
 * Raychat's notifications, all local (no push service of any kind): one per conversation with
 * its newest messages and their text, on the high-importance "Messages" channel; the quiet
 * "Running" one the foreground service must show; and one when Sol stops accepting Raychat.
 * A conversation's notification goes away when it is read, here or on another device.
 *
 * Lock screen: message notifications are VISIBILITY_PRIVATE with a public version that says only
 * "New message", so a locked phone shows neither who wrote nor what. (Android shows the private
 * text once unlocked; a person can still choose "show all content" in Android's settings.)
 */
final class Notifier {
    static final String MESSAGES = "messages", RUNNING = "running", ACCOUNT = "account";
    static final int RUNNING_ID = 1, ACCOUNT_ID = 2;
    private static final int KEEP = 6;
    private static final Map<String, List<String>> lines = new HashMap<>();

    static void channels(Context c) {
        NotificationManager nm = c.getSystemService(NotificationManager.class);
        NotificationChannel m = new NotificationChannel(MESSAGES, "Messages", NotificationManager.IMPORTANCE_HIGH);
        m.setDescription("New messages. The lock screen shows only that a message came, not who sent it or what it says.");
        m.setLockscreenVisibility(Notification.VISIBILITY_PRIVATE);
        NotificationChannel r = new NotificationChannel(RUNNING, "Running in the background", NotificationManager.IMPORTANCE_MIN);
        r.setDescription("Keeps Raychat connected so new messages can notify you. You can hide this one.");
        r.setShowBadge(false);
        NotificationChannel a = new NotificationChannel(ACCOUNT, "Connection to Sol", NotificationManager.IMPORTANCE_DEFAULT);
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
        c.getSystemService(NotificationManager.class).cancel(idFor(peer));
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
