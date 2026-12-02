package org.ptunnel.desktop

import com.google.zxing.BarcodeFormat
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.EncodeHintType
import com.google.zxing.MultiFormatReader
import com.google.zxing.RGBLuminanceSource
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeWriter
import com.google.zxing.qrcode.decoder.ErrorCorrectionLevel
import org.ptunnel.shared.core.QrMatrix
import org.ptunnel.shared.data.parseAddInput
import java.awt.FileDialog
import java.awt.Frame
import java.io.File
import javax.imageio.ImageIO

/** Asks for a picture file and reads the pair code's QR code in it; null when cancelled or no code is there. */
fun pickQrImage(parent: Frame?): String? {
    val d = FileDialog(parent, "QR", FileDialog.LOAD)
    d.setFilenameFilter { _, name -> name.lowercase().let { n -> listOf(".png", ".jpg", ".jpeg", ".bmp", ".gif").any { n.endsWith(it) } } }
    d.isVisible = true
    val name = d.file ?: return null
    return decodeQr(File(d.directory, name))
}

/** What the add sheet can use from a file the user picks: a picture of a QR code, or a text file (a saved message, a list of links). */
fun pickCodeFile(parent: Frame?): String? {
    val d = FileDialog(parent, "PTunnel", FileDialog.LOAD)
    d.isVisible = true
    val name = d.file ?: return null
    return codeFromFile(File(d.directory, name))
}

fun codeFromFile(f: File): String? {
    if (!f.isFile || f.length() > 8L shl 20) return null
    val ext = f.extension.lowercase()
    if (ext in listOf("png", "jpg", "jpeg", "bmp", "gif")) return decodeQr(f)?.takeIf { !parseAddInput(it).isEmpty }
    if (f.length() > 200 * 1024) return null
    return runCatching { f.readText() }.getOrNull()?.takeIf { !parseAddInput(it).isEmpty }
}

/** The QR code of [text] as modules without a margin; null when it does not fit. */
fun encodeQr(text: String): QrMatrix? = runCatching {
    val hints = mapOf(EncodeHintType.ERROR_CORRECTION to ErrorCorrectionLevel.L, EncodeHintType.MARGIN to 0)
    val m = QRCodeWriter().encode(text, BarcodeFormat.QR_CODE, 0, 0, hints)
    QrMatrix(m.width, BooleanArray(m.width * m.height) { m.get(it % m.width, it / m.width) })
}.getOrNull()

fun decodeQr(f: File): String? {
    val img = runCatching { ImageIO.read(f) }.getOrNull() ?: return null
    val px = IntArray(img.width * img.height)
    img.getRGB(0, 0, img.width, img.height, px, 0, img.width)
    val bmp = BinaryBitmap(HybridBinarizer(RGBLuminanceSource(img.width, img.height, px)))
    val hints = mapOf(DecodeHintType.POSSIBLE_FORMATS to listOf(BarcodeFormat.QR_CODE), DecodeHintType.TRY_HARDER to true)
    return runCatching { MultiFormatReader().decode(bmp, hints).text.trim() }.getOrNull()
}
