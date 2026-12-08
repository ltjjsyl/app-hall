import SwiftUI
import UIKit

/// Renders live mobile-viewport frames from the cloud browser and maps thumb taps & pan scrolling directly
/// to remote CSS viewport coordinates — eliminating desktop VNC pinch-zoom and tiny virtual cursors.
struct TouchScreencastCanvasView: UIViewRepresentable {
    let frameData: Data?
    let remoteViewportSize: CGSize
    let onTap: (CGPoint) -> Void
    let onScroll: (CGPoint, CGPoint) -> Void

    func makeCoordinator() -> Coordinator {
        Coordinator(parent: self)
    }

    func makeUIView(context: Context) -> UIImageView {
        let imageView = UIImageView()
        imageView.contentMode = .scaleAspectFit
        imageView.isUserInteractionEnabled = true
        imageView.backgroundColor = .black

        let tap = UITapGestureRecognizer(target: context.coordinator, action: #selector(Coordinator.handleTap(_:)))
        imageView.addGestureRecognizer(tap)

        let pan = UIPanGestureRecognizer(target: context.coordinator, action: #selector(Coordinator.handlePan(_:)))
        imageView.addGestureRecognizer(pan)

        return imageView
    }

    func updateUIView(_ uiView: UIImageView, context: Context) {
        context.coordinator.parent = self
        if let frameData, let image = UIImage(data: frameData) {
            uiView.image = image
        }
    }

    final class Coordinator: NSObject {
        var parent: TouchScreencastCanvasView
        private var lastPanTranslation: CGPoint = .zero

        init(parent: TouchScreencastCanvasView) {
            self.parent = parent
        }

        @objc func handleTap(_ recognizer: UITapGestureRecognizer) {
            guard let view = recognizer.view else { return }
            let loc = recognizer.location(in: view)
            if let mapped = mapPointToRemoteViewport(loc, in: view.bounds.size) {
                parent.onTap(mapped)
            }
        }

        @objc func handlePan(_ recognizer: UIPanGestureRecognizer) {
            guard let view = recognizer.view else { return }
            if recognizer.state == .began {
                lastPanTranslation = .zero
            }
            let current = recognizer.translation(in: view)
            // Natural iOS touch scrolling: finger moves up -> scroll down (positive wheel deltaY)
            let dx = -(current.x - lastPanTranslation.x)
            let dy = -(current.y - lastPanTranslation.y)
            lastPanTranslation = current

            let origin = mapPointToRemoteViewport(recognizer.location(in: view), in: view.bounds.size)
                ?? CGPoint(x: parent.remoteViewportSize.width / 2, y: parent.remoteViewportSize.height / 2)
            parent.onScroll(origin, CGPoint(x: dx, y: dy))
        }

        private func mapPointToRemoteViewport(_ point: CGPoint, in containerSize: CGSize) -> CGPoint? {
            let remote = parent.remoteViewportSize
            guard remote.width > 0, remote.height > 0, containerSize.width > 0, containerSize.height > 0 else {
                return nil
            }
            let scale = min(containerSize.width / remote.width, containerSize.height / remote.height)
            let drawnWidth = remote.width * scale
            let drawnHeight = remote.height * scale
            let offsetX = (containerSize.width - drawnWidth) / 2
            let offsetY = (containerSize.height - drawnHeight) / 2

            let rx = (point.x - offsetX) / scale
            let ry = (point.y - offsetY) / scale
            guard rx >= 0, rx <= remote.width, ry >= 0, ry <= remote.height else {
                return nil
            }
            return CGPoint(x: rx.rounded(), y: ry.rounded())
        }
    }
}
