package org.ptunnel.android.ui

import android.graphics.BitmapFactory
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalContext
import com.google.zxing.BarcodeFormat
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.EncodeHintType
import com.google.zxing.MultiFormatReader
import com.google.zxing.RGBLuminanceSource
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeWriter
import com.google.zxing.qrcode.decoder.ErrorCorrectionLevel
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.ptunnel.android.R
import org.ptunnel.shared.core.QrMatrix
import org.ptunnel.shared.data.parseAddInput
import java.io.ByteArrayOutputStream
import java.io.InputStream

/** The QR code of [text] as modules without a margin (the screen draws its own quiet zone); null when it does not fit. */
fun encodeQr(text: String): QrMatrix? = runCatching {
    val hints = mapOf(EncodeHintType.ERROR_CORRECTION to ErrorCorrectionLevel.L, EncodeHintType.MARGIN to 0)
    val m = QRCodeWriter().encode(text, BarcodeFormat.QR_CODE, 0, 0, hints)
    QrMatrix(m.width, BooleanArray(m.width * m.height) { m.get(it % m.width, it / m.width) })
}.getOrNull()

private const val MAX_FILE = 8 shl 20

private fun readCapped(i: InputStream): ByteArray? {
    val out = ByteArrayOutputStream()
    val buf = ByteArray(8192)
    var total = 0
    while (true) {
        val n = i.read(buf)
        if (n < 0) break
        total += n
        if (total > MAX_FILE) return null
        out.write(buf, 0, n)
    }
    return out.toByteArray()
}

/** What the add sheet can use in a file: its text (a saved message, a list of links), or the text of a QR code in a picture. */
private fun codeFromBytes(b: ByteArray): String? {
    val text = if (b.size <= 200_000) runCatching { String(b, Charsets.UTF_8) }.getOrNull() else null
    if (text != null && !parseAddInput(text).isEmpty) return text
    val bmp = BitmapFactory.decodeByteArray(b, 0, b.size) ?: return null
    val px = IntArray(bmp.width * bmp.height)
    bmp.getPixels(px, 0, bmp.width, 0, 0, bmp.width, bmp.height)
    val bin = BinaryBitmap(HybridBinarizer(RGBLuminanceSource(bmp.width, bmp.height, px)))
    val hints = mapOf(DecodeHintType.POSSIBLE_FORMATS to listOf(BarcodeFormat.QR_CODE), DecodeHintType.TRY_HARDER to true)
    return MultiFormatReader().decode(bin, hints).text?.takeIf { !parseAddInput(it).isEmpty }
}

/** "Open a file": a text file with codes or links, or a picture of a QR code. */
@Composable
fun FileButton(setCode: (String) -> Unit) {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var failed by remember { mutableStateOf(false) }
    val pick = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri ->
        if (uri != null) scope.launch {
            val code = withContext(Dispatchers.IO) {
                runCatching { ctx.contentResolver.openInputStream(uri)?.use { readCapped(it) }?.let { codeFromBytes(it) } }.getOrNull()
            }
            failed = code == null
            if (code != null) setCode(code)
        }
    }
    OutlinedButton(onClick = { pick.launch(arrayOf("*/*")) }) { Text(ctx.getString(R.string.import_file)) }
    if (failed) Text(ctx.getString(R.string.file_no_code), color = MaterialTheme.colorScheme.error)
}
