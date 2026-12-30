import Foundation
import Testing

struct RunnerTests {
  @Test func bundleTransportPolicy() {
    let info = Bundle.main.infoDictionary
    #expect(info?["CFBundleDisplayName"] as? String == "随行助手")
    #expect(info?["NSAppTransportSecurity"] == nil)
  }
}
