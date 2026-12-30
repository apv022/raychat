package app.raychat;

import android.content.ContentProvider;
import android.content.ContentValues;
import android.database.Cursor;
import android.database.MatrixCursor;
import android.net.Uri;
import android.os.ParcelFileDescriptor;
import android.provider.OpenableColumns;
import android.webkit.MimeTypeMap;

import java.io.File;
import java.io.FileNotFoundException;
import java.io.IOException;

/**
 * Hands one received file to another app ("Open with…") without a public copy: the file sits in
 * the cache's open/ folder and another app may read it only through a content:// URI that
 * MainActivity grants for that one intent. Read-only; not exported; nothing outside open/ is
 * reachable (paths are resolved and checked). Framework only, so no androidx FileProvider.
 */
public final class OpenProvider extends ContentProvider {
    static final String AUTHORITY = "app.raychat.open";

    static Uri uriFor(File f) {
        return new Uri.Builder().scheme("content").authority(AUTHORITY)
                .appendPath(f.getParentFile().getName()).appendPath(f.getName()).build();
    }

    private File fileFor(Uri u) throws FileNotFoundException {
        if (getContext() == null || u.getPathSegments().size() != 2) throw new FileNotFoundException();
        File base = Files.openDir(getContext());
        File f = new File(new File(base, u.getPathSegments().get(0)), u.getPathSegments().get(1));
        try {
            String b = base.getCanonicalPath() + File.separator;
            if (!f.getCanonicalPath().startsWith(b) || !f.isFile()) throw new FileNotFoundException();
        } catch (IOException e) {
            throw new FileNotFoundException();
        }
        return f;
    }

    @Override
    public boolean onCreate() { return true; }

    @Override
    public ParcelFileDescriptor openFile(Uri u, String mode) throws FileNotFoundException {
        if (!"r".equals(mode)) throw new SecurityException("read-only");
        return ParcelFileDescriptor.open(fileFor(u), ParcelFileDescriptor.MODE_READ_ONLY);
    }

    @Override
    public Cursor query(Uri u, String[] projection, String selection, String[] args, String sort) {
        File f;
        try { f = fileFor(u); } catch (FileNotFoundException e) { return null; }
        String[] cols = projection != null ? projection : new String[]{OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE};
        MatrixCursor c = new MatrixCursor(cols, 1);
        Object[] row = new Object[cols.length];
        for (int i = 0; i < cols.length; i++) {
            if (OpenableColumns.DISPLAY_NAME.equals(cols[i])) row[i] = f.getName();
            else if (OpenableColumns.SIZE.equals(cols[i])) row[i] = f.length();
        }
        c.addRow(row);
        return c;
    }

    @Override
    public String getType(Uri u) {
        String name = u.getLastPathSegment();
        int dot = name == null ? -1 : name.lastIndexOf('.');
        String t = dot < 0 ? null : MimeTypeMap.getSingleton().getMimeTypeFromExtension(name.substring(dot + 1).toLowerCase());
        return t != null ? t : "application/octet-stream";
    }

    @Override
    public Uri insert(Uri u, ContentValues v) { throw new UnsupportedOperationException(); }

    @Override
    public int delete(Uri u, String s, String[] a) { throw new UnsupportedOperationException(); }

    @Override
    public int update(Uri u, ContentValues v, String s, String[] a) { throw new UnsupportedOperationException(); }
}
