package org.ptunnel.shared.data

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.doubleOrNull
import kotlinx.serialization.json.jsonObject

// Small readers with org.json's opt* meaning (missing or null = "", 0, false), so the code that moved from org.json to
// kotlinx.serialization (common to Android and the desktop) reads the core's JSON exactly as before.

/** Parses a JSON object, or null when the text is not one. */
fun parseObject(text: String): JsonObject? = runCatching { Json.parseToJsonElement(text).jsonObject }.getOrNull()

/** Parses a JSON object or throws (like `JSONObject(text)`). */
fun requireObject(text: String): JsonObject = Json.parseToJsonElement(text).jsonObject

private fun JsonObject.prim(key: String): JsonPrimitive? = (this[key] as? JsonPrimitive)?.takeIf { it !is JsonNull }

fun JsonObject.str(key: String): String = prim(key)?.content ?: ""

fun JsonObject.double(key: String, def: Double = Double.NaN): Double =
    prim(key)?.let { it.doubleOrNull ?: it.content.toDoubleOrNull() } ?: def

fun JsonObject.long(key: String): Long = double(key, 0.0).let { if (it.isNaN()) 0L else it.toLong() }

fun JsonObject.int(key: String): Int = long(key).toInt()

fun JsonObject.bool(key: String): Boolean = prim(key)?.let { it.booleanOrNull ?: it.content.equals("true", true) } ?: false

fun JsonObject.array(key: String): JsonArray? = this[key] as? JsonArray

fun JsonObject.obj(key: String): JsonObject? = this[key] as? JsonObject

/** A string field that must be there (like `getString`). */
fun JsonObject.need(key: String): String = prim(key)?.content ?: throw IllegalArgumentException("missing $key")

fun JsonArray.objAt(i: Int): JsonObject = this[i].jsonObject

fun JsonArray.strAt(i: Int): String = (this[i] as JsonPrimitive).content

/** A JSON object with one "error" string (what the screens show for a failed core call). */
fun errorObject(msg: String?): JsonObject = JsonObject(mapOf("error" to JsonPrimitive(msg)))

fun JsonObject.with(key: String, value: JsonElement): JsonObject = JsonObject(this + (key to value))
