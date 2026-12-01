class Knopher < Formula
  desc "Zero-dependency local CLI for OKF v0.3 Markdown knowledge bundles"
  homepage "https://github.com/georgebuilds/knopher"
  url "https://github.com/georgebuilds/knopher/archive/refs/tags/v0.1.0.tar.gz"
  sha256 "REPLACE_WITH_TAG_TARBALL_SHA256"
  license "MIT"

  depends_on "go" => :build

  def install
    ENV["CGO_ENABLED"] = "0"
    ldflags = "-s -w -X github.com/georgebuilds/knopher/internal/cli.Version=#{version}"
    system "go", "build", *std_go_args(ldflags:), "./cmd/knopher"
    bin.install_symlink "knopher" => "knp"
  end

  test do
    (testpath/"index.md").write <<~MD
      ---
      okf_version: "0.3"
      title: Test Bundle
      ---
    MD
    (testpath/"orders.md").write <<~MD
      ---
      type: Metric
      title: Customer Orders
      tags: [sales]
      status: stable
      ---

      # Overview

      Recognized customer orders.
    MD

    system bin/"knopher", "--root", testpath, "validate"
    assert_match "orders.md", shell_output("#{bin}/knp --root #{testpath} search orders")
  end
end
