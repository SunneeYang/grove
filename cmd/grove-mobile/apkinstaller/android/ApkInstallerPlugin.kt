package dev.mygo

import android.content.ActivityNotFoundException
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.core.content.FileProvider
import org.json.JSONObject
import java.io.File

class ApkInstallerPlugin : MyGoPlugin {
    override fun call(method: String, args: JSONObject, reply: PluginReply) {
        if (method != "install") {
            reply.failure(PluginFailure("NoMethod", method))
            return
        }
        val rawPath = args.optString("path").trim()
        if (rawPath.isEmpty()) {
            reply.failure(PluginFailure("InvalidPath", "apk path is required"))
            return
        }

        val ctx = PluginHost.context
        val file = try {
            File(rawPath).canonicalFile
        } catch (e: Exception) {
            reply.failure(PluginFailure("InvalidPath", e.message ?: "invalid apk path"))
            return
        }

        val cacheRoot = ctx.cacheDir.canonicalFile
        val filesRoot = ctx.filesDir.canonicalFile
        if (!isInsideDir(file, cacheRoot) && !isInsideDir(file, filesRoot)) {
            reply.failure(PluginFailure("InvalidPath", "apk path must be inside app storage"))
            return
        }
        if (!file.exists() || !file.isFile) {
            reply.failure(PluginFailure("NotFound", "apk file not found"))
            return
        }

        val launcher = PluginHost.activity ?: ctx
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && !ctx.packageManager.canRequestPackageInstalls()) {
            val settingsIntent = Intent(
                Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
                Uri.parse("package:" + ctx.packageName),
            ).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            try {
                launcher.startActivity(settingsIntent)
            } catch (_: ActivityNotFoundException) {
                // Still report PermissionRequired so Go UI guides the user.
            }
            reply.failure(
                PluginFailure(
                    "PermissionRequired",
                    "Allow installing unknown apps for Grove, then tap Install again.",
                ),
            )
            return
        }

        try {
            val uri = FileProvider.getUriForFile(ctx, ctx.packageName + ".mygo.files", file)
            val installIntent = Intent(Intent.ACTION_VIEW)
                .setDataAndType(uri, "application/vnd.android.package-archive")
                .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
            launcher.startActivity(installIntent)
            reply.success(null)
        } catch (e: Exception) {
            reply.failure(PluginFailure("Failed", e.message ?: e.toString()))
        }
    }

    private fun isInsideDir(target: File, root: File): Boolean {
        val rootPath = root.path
        val prefix = if (rootPath.endsWith(File.separator)) rootPath else rootPath + File.separator
        return target.path.startsWith(prefix)
    }
}
