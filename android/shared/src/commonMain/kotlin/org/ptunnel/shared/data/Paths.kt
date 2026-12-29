package org.ptunnel.shared.data

import kotlin.math.roundToInt

// A subscription can list several paths to the same server and user: lines that differ in the carrier (ws, http, chunk), the server
// address (direct or a Cloudflare hostname) or the edge addresses. They arrive as separate profiles with the same [Profile.group];
// the Servers screen shows them as one row that expands, a connect picks the best path, and a path that stops working is replaced
// by the next best one (see [PathFailover]).

/** The profiles with the same group (the same exit and user, whether added by hand or from a subscription) are paths of one server; one without a group is a server of its own. */
val Profile.groupKey: String get() = if (group.isEmpty()) "p:$id" else "g:$group"

/** One server of the list: its [paths] (one or more, in the saved order). */
data class ServerGroup(val key: String, val name: String, val paths: List<Profile>) {
    val multi: Boolean get() = paths.size > 1
}

/** The words two names have in common at their start ("Helsinki ws" and "Helsinki http": "Helsinki"); "" when there are none. */
private fun commonWordPrefix(a: String, b: String): String {
    val x = a.trim().split(' ').filter { it.isNotEmpty() }
    val y = b.trim().split(' ').filter { it.isNotEmpty() }
    var n = 0
    while (n < x.size && n < y.size && x[n].equals(y[n], ignoreCase = true)) n++
    return x.take(n).joinToString(" ")
}

/** What a server with several paths is called: the start the paths' names share, minus dangling separators; else the first name. */
fun groupName(paths: List<Profile>): String {
    val first = paths.first().name
    if (paths.size == 1) return first
    var common = paths.drop(1).fold(first) { acc, p -> commonWordPrefix(acc, p.name) }
    common = common.trimEnd(' ', '-', '·', '|', '/', ':', '(', '[', ',', '–', '—')
    return common.ifEmpty { first }
}

/** Groups [list] by [groupKey]; the groups keep the order of their first path. */
fun groupServers(list: List<Profile>): List<ServerGroup> {
    val byKey = LinkedHashMap<String, MutableList<Profile>>()
    for (p in list) byKey.getOrPut(p.groupKey) { ArrayList() }.add(p)
    return byKey.map { (k, v) -> ServerGroup(k, groupName(v), v) }
}

/** The host of a profile's server without the port ("hel.example.org"). */
fun serverHost(p: Profile): String = p.server.substringBeforeLast(':').trim('[', ']')

/** What tells one path from another: "ws · hel.example.org". */
fun pathLabel(p: Profile): String = listOf(p.effectiveCarrier, serverHost(p)).filter { it.isNotEmpty() }.joinToString(" · ")

/** Pings within the same 10 ms step count as a tie, and the speed decides. */
private fun pingBucket(ms: Int?): Int = if (ms == null) Int.MAX_VALUE else ms / 10

private fun downKey(r: SpeedResult?): Int = if (r != null && r.ok) (r.downMbit * 10).roundToInt() else -1

/**
 * The paths best first: the lowest recent ping that passed (a ping that failed or was not made ranks after every one that
 * passed), pings in the same 10 ms step ordered by download speed, then by ping, then by the saved order.
 */
fun rankPaths(paths: List<Profile>, latency: Map<String, LatencyResult>, speeds: Map<String, SpeedResult>): List<Profile> =
    paths.withIndex().sortedWith(
        compareBy<IndexedValue<Profile>>(
            { pingBucket(latency[it.value.id]?.ms) },
            { -downKey(speeds[it.value.id]) },
            { latency[it.value.id]?.ms ?: Int.MAX_VALUE },
            { it.index },
        ),
    ).map { it.value }

/** The path a connect to [g] uses: the one the user pinned, else the best one. */
fun pathToConnect(g: ServerGroup, pinned: Map<String, String>, latency: Map<String, LatencyResult>, speeds: Map<String, SpeedResult>): Profile {
    pinned[g.key]?.let { id -> g.paths.firstOrNull { it.id == id } }?.let { return it }
    return rankPaths(g.paths, latency, speeds).first()
}

/** True when the user pinned a path of [key] that still exists among [paths]. */
fun isPinned(key: String, paths: List<Profile>, pinned: Map<String, String>): Boolean = pinned[key]?.let { id -> paths.any { it.id == id } } == true

/**
 * The server list in the order of [mode], favourites first. A server with several paths stands for its best one (the pinned one
 * when there is a pin), and is a favourite when any of its paths is.
 */
fun sortGroups(
    groups: List<ServerGroup>, favorites: Set<String>, latency: Map<String, LatencyResult>, speeds: Map<String, SpeedResult>, mode: SortMode,
    pinned: Map<String, String> = emptyMap(),
): List<ServerGroup> {
    val rep = groups.associateWith { pathToConnect(it, pinned, latency, speeds) }
    val byRep = rep.entries.associate { (g, p) -> p.id to g }
    val favReps = groups.filter { g -> g.paths.any { it.id in favorites } }.map { rep.getValue(it).id }.toSet()
    return sortProfiles(rep.values.toList(), favReps, latency, speeds, mode).map { byRep.getValue(it.id) }
}

/** The groups whose name or any path's server contains [query] (ignoring case); everything for a blank query. */
fun filterGroups(groups: List<ServerGroup>, query: String): List<ServerGroup> {
    val q = query.trim()
    if (q.isEmpty()) return groups
    return groups.filter { g -> g.name.contains(q, ignoreCase = true) || g.paths.any { it.name.contains(q, ignoreCase = true) || it.server.contains(q, ignoreCase = true) } }
}

/**
 * The paths a speed test measures: the [n] with the lowest ping among the ones that answered, minus the ones that have a speed
 * result younger than [Speeds.FRESH_MS] (unless [force]: "Test again"). Ones whose ping failed or was not made are never tested here.
 */
fun speedCandidates(list: List<Profile>, latency: Map<String, LatencyResult>, speeds: Map<String, SpeedResult>, n: Int, nowMs: Long, force: Boolean): List<Profile> {
    val lowest = list.filter { latency[it.id]?.ms != null }.sortedBy { latency[it.id]?.ms ?: Int.MAX_VALUE }.take(n.coerceAtLeast(0))
    return if (force) lowest else lowest.filter { !Speeds.fresh(speeds[it.id], nowMs) }
}
