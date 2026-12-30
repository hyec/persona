import SwiftUI

/// Editorial warm-paper and charcoal design tokens for Persona Year in Review (`AnnualReviewSheet`,
/// `AnnualReviewBannerCard`). Tuned to harmonize with `AnnualReviewHero.imageset` in both Light and Dark appearances
/// while keeping every text/surface pair at WCAG AA contrast (>= 4.5:1) and respecting `UsageColor` for token kinds.
extension Theme {
    nonisolated enum AnnualReview {
        // MARK: Surfaces & Borders

        /// Warm archival paper in Light mode; deep charcoal espresso in Dark mode.
        static let canvas = Color(light: 0xF7F1E8, dark: 0x151210)
        /// Elevated editorial card surface.
        static let cardSurface = Color(light: 0xFFFDF9, dark: 0x201B18)
        /// Subtle warm parchment hairline border around editorial cards.
        static let cardBorder = Color(light: 0xE6DAC7, dark: 0x352D27)
        /// Warm stationery paper for the annual letter invitation card.
        static let letterSurface = Color(light: 0xFBF5EA, dark: 0x251F1A)
        /// Delicate stationery rule border.
        static let letterBorder = Color(light: 0xE1CFAF, dark: 0x42362C)
        /// Soft inset surface behind the collapsible prompt editor.
        static let editorSurface = Color(light: 0xFFFFFF, dark: 0x191512)
        /// Leading gradient stop blending smoothly into the left margin of `AnnualReviewHero`.
        static let heroScrim = Color(light: 0xFBF4E9, dark: 0x1A1512)

        // MARK: Ink & Accents

        /// Rich warm charcoal ink on paper / luminous parchment ink on dark charcoal.
        static let inkPrimary = Color(light: 0x231C17, dark: 0xF5EDE3)
        /// Secondary warm sepia ink (>= 4.5:1 on both `canvas` and `cardSurface`).
        static let inkSecondary = Color(light: 0x62554A, dark: 0xB8A99A)
        /// Warm vermilion-coral matching the Persona ghost's blush and wax seal; peaks & primary CTA.
        static let accentWarm = Color(light: 0xC94B1E, dark: 0xF07B4B)
        /// Soft wash behind badges, highlight chips, and selected states.
        static let accentWarmSoft = Color(light: 0xC94B1E, dark: 0xF07B4B).opacity(0.14)
        /// Gentle warm amber gold for secondary milestone highlights.
        static let goldAccent = Color(light: 0xB0731C, dark: 0xE5B45B)
        /// Soft gold wash behind peak-day / streak icons.
        static let goldSoft = Color(light: 0xB0731C, dark: 0xE5B45B).opacity(0.14)
        /// Soft warm track behind monthly bars and proportion bars.
        static let barTrack = Color(light: 0xEFE6D8, dark: 0x2E2722)
        /// Calm resting bar fill for non-peak months.
        static let barRest = Color(light: 0xC8B8A2, dark: 0x5C4F44)
        /// Hovered or tapped month bar fill.
        static let barSelected = Color(light: 0x8F4B2C, dark: 0xD98E68)
        /// Subtle warm drop shadow under editorial cards in Light mode.
        static let cardShadow = Color(light: 0x3D2A1A, dark: 0x000000).opacity(0.08)

        // MARK: Layout & Geometry

        static let heroAspectRatio: CGFloat = 16.0 / 9.0
        static let heroMinHeightCompact: CGFloat = 212
        static let heroMinHeightRegular: CGFloat = 268
        static let sheetMaxWidth: CGFloat = 720
        static let cardRadius: CGFloat = 20
        static let innerRadius: CGFloat = 14
        static let monthChartHeight: CGFloat = 132
        static let monthBarMinHeight: CGFloat = 6
        static let monthBarRadius: CGFloat = 5
        static let ribbonHeight: CGFloat = 8
        static let progressBarHeight: CGFloat = 7
        static let letterEditorMinHeight: CGFloat = 164
        static let bannerThumbWidth: CGFloat = 76
        static let bannerThumbHeight: CGFloat = 46
        static let hairline: CGFloat = 1
        static let shadowRadius: CGFloat = 12
        static let shadowY: CGFloat = 4
        static let heroScrimMidOpacity: Double = 0.78
        static let heroScrimTrailOpacity: Double = 0.0
    }
}
