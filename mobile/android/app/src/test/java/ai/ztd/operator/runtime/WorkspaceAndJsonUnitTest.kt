// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package ai.ztd.operator.runtime

import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test

class WorkspaceAndJsonUnitTest {
    @Test
    fun sanitizeFilename_stripsPathsAndBlocksTraversal() {
        assertEquals("notes.md", WorkspaceAndModelManager.sanitizeFilename("notes.md"))
        assertEquals("gemma.gguf", WorkspaceAndModelManager.sanitizeFilename("/sdcard/Download/gemma.gguf"))
        assertEquals("report.txt", WorkspaceAndModelManager.sanitizeFilename("C:\\temp\\report.txt"))

        assertThrows(IllegalArgumentException::class.java) {
            WorkspaceAndModelManager.sanitizeFilename("..")
        }
        assertThrows(IllegalArgumentException::class.java) {
            WorkspaceAndModelManager.sanitizeFilename("foo..bar")
        }
        assertThrows(IllegalArgumentException::class.java) {
            WorkspaceAndModelManager.sanitizeFilename(".ztd")
        }
        assertThrows(IllegalArgumentException::class.java) {
            WorkspaceAndModelManager.sanitizeFilename("   ")
        }
    }

    @Test
    fun parseAuditSummary_decodesGoBridgeJSON() {
        val raw = """
            {
              "operator_id": "op-mobile-1",
              "session_id": "sess-1",
              "chain_seq": 7,
              "chain_hash": "abcdef1234",
              "recent_events": [
                {
                  "id": 42,
                  "timestamp": "2026-12-17T20:00:00Z",
                  "type": "ztd.v1.operator.file.edit.completed",
                  "execution_id": "exec-1",
                  "exit_code": 0,
                  "duration_ms": 14
                }
              ]
            }
        """.trimIndent()

        val summary = MobileJsonParsers.parseAuditSummary(raw)
        assertEquals("op-mobile-1", summary.operatorId)
        assertEquals("sess-1", summary.sessionId)
        assertEquals(7L, summary.chainSeq)
        assertEquals("abcdef1234", summary.chainHash)
        assertEquals(1, summary.recentEvents.size)
        assertEquals(42L, summary.recentEvents[0].id)
        assertEquals("ztd.v1.operator.file.edit.completed", summary.recentEvents[0].type)
    }

    @Test
    fun parseLocalModels_decodesGoBridgeJSON() {
        val raw = """
            [
              {"name": "gemma-4-e2b", "rel_path": "gemma-4-e2b.gguf", "size_bytes": 123456}
            ]
        """.trimIndent()

        val models = MobileJsonParsers.parseLocalModels(raw)
        assertEquals(1, models.size)
        assertEquals("gemma-4-e2b", models[0].name)
        assertEquals("gemma-4-e2b.gguf", models[0].relPath)
        assertEquals(123456L, models[0].sizeBytes)
    }
}
