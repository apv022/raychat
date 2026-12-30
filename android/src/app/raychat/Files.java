package app.raychat;

import android.content.ContentResolver;
import android.content.Context;
import android.database.Cursor;
import android.net.Uri;
import android.provider.OpenableColumns;

import org.json.JSONException;
import org.json.JSONObject;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;

/**
 * Moving files between Android and the backend, always over loopback with the UI cookie (the
 * backend admits nothing else). Files are decrypted only by the backend; what Android holds is
 * what the person picked, shared or saved.
 *
 *   upload    a shared content:// stream → PUT /upload, as the page's own upload does
 *   download  GET /file/... → a document the person chose (Save) or the open/ cache (Open with)
 *
 * Saved files are the person's own copies: deleting a message never touches them.
 */
final class Files {
    private Files() {}

    /** What a content:// item is called and how big it is (-1 when the provider does not say). */
    static final class Meta {
        String name = "file";
        long size = -1;
        String type = "";
    }

    static Meta meta(ContentResolver cr, Uri u) {
        Meta m = new Meta();
        String t = cr.getType(u);
        if (t != null) m.type = t;
        try (Cursor c = cr.query(u, new String[]{OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE}, null, null, null)) {
            if (c != null && c.moveToFirst()) {
                int n = c.getColumnIndex(OpenableColumns.DISPLAY_NAME), s = c.getColumnIndex(OpenableColumns.SIZE);
                if (n >= 0 && !c.isNull(n)) m.name = c.getString(n);
                if (s >= 0 && !c.isNull(s)) m.size = c.getLong(s);
            }
        } catch (RuntimeException ignored) {
            // a provider that cannot answer: keep the defaults
        }
        if (m.name.lastIndexOf('/') >= 0) m.name = m.name.substring(m.name.lastIndexOf('/') + 1);
        return m;
    }

    private static HttpURLConnection conn(String origin, String secret, String path) throws IOException {
        HttpURLConnection c = (HttpURLConnection) new URL(origin + path).openConnection();
        c.setRequestProperty("Cookie", "raychat_ui=" + secret);
        c.setConnectTimeout(10_000);
        c.setReadTimeout(120_000);
        c.setUseCaches(false);
        c.setInstanceFollowRedirects(false);
        return c;
    }

    /** PUT /upload; returns the backend's {"upload","size"} plus name and type, for the page. */
    static JSONObject upload(ContentResolver cr, Uri u, String origin, String secret) throws IOException, JSONException {
        Meta m = meta(cr, u);
        String q = "?name=" + URLEncoder.encode(m.name, "UTF-8") + "&type=" + URLEncoder.encode(m.type, "UTF-8");
        HttpURLConnection c = conn(origin, secret, "/upload" + q);
        c.setRequestMethod("PUT");
        // The backend takes writes only from its own origin (the WebView's); Android's
        // HttpURLConnection sends this header as given (desktop Java would drop it).
        c.setRequestProperty("Origin", origin);
        c.setDoOutput(true);
        if (m.size >= 0) c.setFixedLengthStreamingMode(m.size); else c.setChunkedStreamingMode(64 << 10);
        try (InputStream in = cr.openInputStream(u); OutputStream out = c.getOutputStream()) {
            if (in == null) throw new IOException("the sharing app gave nothing to read");
            copy(in, out);
        }
        int code = c.getResponseCode();
        String body = read(code < 400 ? c.getInputStream() : c.getErrorStream());
        c.disconnect();
        if (code != 200) {
            String msg = "upload failed (" + code + ")";
            try { msg = new JSONObject(body).getJSONObject("error").getString("message"); } catch (JSONException ignored) { /* not JSON */ }
            throw new IOException(msg);
        }
        JSONObject o = new JSONObject(body);
        o.put("name", m.name);
        o.put("type", m.type);
        return o;
    }

    /** Runs one of Raychat's own actions on the backend, as the page does (POST /_sol/v1/actions/call). */
    static void action(String origin, String secret, String action, JSONObject args) throws IOException, JSONException {
        byte[] body = new JSONObject().put("action", action).put("args", args).toString().getBytes(StandardCharsets.UTF_8);
        HttpURLConnection c = conn(origin, secret, "/_sol/v1/actions/call");
        c.setRequestMethod("POST");
        c.setRequestProperty("Origin", origin);
        c.setRequestProperty("Content-Type", "application/json");
        c.setReadTimeout(15_000);
        c.setDoOutput(true);
        c.setFixedLengthStreamingMode(body.length);
        try (OutputStream out = c.getOutputStream()) { out.write(body); }
        int code = c.getResponseCode();
        c.disconnect();
        if (code != 200) throw new IOException(action + " failed (" + code + ")");
    }

    /** GET a /file/ path of the backend into out. Throws with the backend's own words on failure. */
    static void download(String origin, String secret, String path, OutputStream out) throws IOException {
        if (!path.startsWith("/file/")) throw new IOException("not a Raychat file");
        HttpURLConnection c = conn(origin, secret, path + (path.contains("?") ? "&" : "?") + "dl=1");
        int code = c.getResponseCode();
        if (code != 200) {
            String body = read(c.getErrorStream());
            c.disconnect();
            String msg = "the file is not available (" + code + ")";
            try { msg = new JSONObject(body).getJSONObject("error").getString("message"); } catch (JSONException ignored) { /* not JSON */ }
            throw new IOException(msg);
        }
        try (InputStream in = c.getInputStream()) {
            copy(in, out);
        } finally {
            c.disconnect();
        }
    }

    /** The open/ cache: one file at a time per name, removed when a newer one is made or the app starts. */
    static File openDir(Context c) {
        File d = new File(c.getCacheDir(), "open");
        if (!d.isDirectory()) d.mkdirs();
        return d;
    }

    /** Clears files handed to other apps earlier; they had their chance to read them. */
    static void clearOpen(Context c) {
        File[] old = openDir(c).listFiles();
        if (old != null) for (File f : old) f.delete();
    }

    /** Downloads into the open/ cache under a safe name; returns the file. */
    static File toOpen(Context c, String origin, String secret, String path, String name) throws IOException {
        File dir = new File(openDir(c), Backend.randomHex(8));
        if (!dir.mkdirs()) throw new IOException("cannot make a folder in the cache");
        File f = new File(dir, safeName(name));
        try (OutputStream out = new FileOutputStream(f)) {
            download(origin, secret, path, out);
        } catch (IOException e) {
            f.delete();
            dir.delete();
            throw e;
        }
        return f;
    }

    static String safeName(String name) {
        String n = name == null ? "" : name.replaceAll("[\\\\/:*?\"<>|\\p{Cntrl}]", "_").trim();
        while (n.startsWith(".")) n = n.substring(1);
        if (n.isEmpty()) n = "file";
        return n.length() > 120 ? n.substring(n.length() - 120) : n;
    }

    /** "No space left" in the person's words when that is what failed. */
    static String explain(IOException e) {
        String m = String.valueOf(e.getMessage());
        if (m.contains("ENOSPC") || m.toLowerCase().contains("no space")) return "There is not enough free space on this phone.";
        return m;
    }

    static void copy(InputStream in, OutputStream out) throws IOException {
        byte[] buf = new byte[64 << 10];
        int n;
        while ((n = in.read(buf)) > 0) out.write(buf, 0, n);
    }

    private static String read(InputStream in) throws IOException {
        if (in == null) return "";
        try (InputStream i = in) {
            java.io.ByteArrayOutputStream b = new java.io.ByteArrayOutputStream();
            copy(i, b);
            return b.toString(StandardCharsets.UTF_8.name());
        }
    }
}
