// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package ztdmobile exposes a gomobile-compatible embeddable API for running a
// sovereign outbound ztd Operator inside a mobile application (Android via
// Kotlin/JNI AAR, and iOS via Swift/XCFramework).
//
// Every exported type and method follows gomobile bind restrictions (primitive
// types, []byte, string, error, structs of exported primitive fields, and
// simple callback interfaces). Mobile Operators always run with the
// WORKSPACE_ONLY execution profile so governed data actions remain strictly
// confined to the app's workspace directory and arbitrary shell execution is
// refused fail closed.
package ztdmobile
