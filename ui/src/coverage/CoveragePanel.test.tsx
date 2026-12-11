import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { demoCoverageRaw } from "../demo/coverage";
import { CoveragePanel } from "./CoveragePanel";
import { parseCoverageReport } from "./parse";

describe("CoveragePanel", () => {
  it("marks verified scope with a check and spells out anything else, with every limit on screen", () => {
    const report = structuredClone(parseCoverageReport(demoCoverageRaw));
    const point = report.observation_points[0];
    if (point === undefined) throw new Error("demo point missing");
    point.scope.verified = point.scope.verified.filter((dimension) => !(dimension.kind === "address-family" && dimension.value === "ipv6"));
    point.scope.expected_unverified = [{ kind: "address-family", value: "ipv6" }];

    render(<CoveragePanel report={report} />);

    const covers = screen.getByRole("group", { name: "What it covers" });
    const ipv4 = within(covers).getByText("IPv4").closest("li")!;
    expect(ipv4.textContent).toContain("✓");
    expect(within(ipv4).getByText("Verified now").className).toBe("visually-hidden");
    const ipv6 = within(covers).getByText("IPv6").closest("li")!;
    expect(within(ipv6).getByText("Expected, not verified").className).not.toContain("visually-hidden");
    // Limits are listed in full, not folded behind a control.
    for (const gap of point.gaps) {
      const item = screen.getByText(gap.summary).closest("li")!;
      expect(item.closest("details")).toBeNull();
      expect(item.textContent).toContain(gap.detail);
      expect(item.textContent).toContain(gap.next_step);
    }
  });

  it("keeps configured, verified, and expected-unverified scope visually distinct", () => {
    const report = structuredClone(parseCoverageReport(demoCoverageRaw));
    const point = report.observation_points[0];
    if (point === undefined) throw new Error("demo point missing");
    report.state = "degraded";
    report.reason = "source-partial";
    report.next_step = "Restore IPv6 neighbor evidence if dual-stack visibility matters.";
    point.state = report.state;
    point.reason = report.reason;
    point.next_step = report.next_step;
    point.scope.verified = point.scope.verified.filter(
      (dimension) => !(dimension.kind === "address-family" && dimension.value === "ipv6"),
    );
    point.scope.expected_unverified = [{ kind: "address-family", value: "ipv6" }];

    render(<CoveragePanel report={report} />);

    expect(screen.getByRole("status", { name: "Coverage status: Needs attention" })).toBeTruthy();
    // One list, each item once, with whether current evidence verifies it.
    const covers = screen.getByRole("group", { name: "What it covers" });
    expect(within(covers).getByText("IPv4").closest("li")!.textContent).toContain("Verified now");
    expect(within(covers).getByText("IPv6").closest("li")!.textContent).toContain("Expected, not verified");
    expect(within(covers).getAllByText("IPv4")).toHaveLength(1);
    expect(covers.textContent).toContain("Your enrolled network");
    expect(covers.textContent).not.toContain("scope.");
    expect(screen.getByText("Device Watch does not observe other devices' traffic")).toBeTruthy();
    expect(screen.getByLabelText("Recommended next step")).toBeTruthy();
  });

  it("shows a family outside the enrolled scope as a known limit, not a source failure", () => {
    const raw = structuredClone(demoCoverageRaw) as {
      observation_points: Array<{
        scope: Record<"configured" | "verified" | "expected_unverified", Array<{ kind: string; value: string }>>;
        sources: Array<{ id: string }>;
        gaps: unknown[];
      }>;
    };
    const point = raw.observation_points[0];
    if (point === undefined) throw new Error("demo point missing");
    const enrolled = (dimension: { kind: string; value: string }) => !(dimension.kind === "address-family" && dimension.value === "ipv6");
    point.scope.configured = point.scope.configured.filter(enrolled);
    point.scope.verified = point.scope.verified.filter(enrolled);
    point.sources = point.sources.filter((source) => source.id !== "ndp-cache");
    point.gaps.push({
      id: "ipv6-not-enrolled",
      kind: "address-family-not-enrolled",
      summary: "IPv6 neighbor evidence is not applicable to this enrolled network",
      detail: "The enrolled interface had no IPv6 prefix, so NDP entries are outside the authorized scope and their absence is not a source failure.",
      next_step: "If this interface later gains an IPv6 prefix, retire and re-enroll the network to bring IPv6 neighbors into scope.",
      dimensions: [{ kind: "address-family", value: "ipv6" }],
      directions: [],
    });

    render(<CoveragePanel report={parseCoverageReport(raw)} />);

    expect(screen.getByRole("status", { name: "Coverage status: Active, with limits" })).toBeTruthy();
    expect(within(screen.getByRole("group", { name: "What it covers" })).queryByText("IPv6")).toBeNull();
    expect(screen.getByText("IPv6 neighbor evidence is not applicable to this enrolled network")).toBeTruthy();
    expect(screen.getByText("Affects: IPv6")).toBeTruthy();
    expect(screen.getByText("Restricted broadcast or multicast can hide devices")).toBeTruthy();
    expect(screen.queryByText("ndp-cache")).toBeNull();
    expect(screen.getByText("Technical source status").closest("details")?.open).toBe(false);
  });

  it("keeps two networks apart and says when evidence found an item nobody configured", () => {
    const report = structuredClone(parseCoverageReport(demoCoverageRaw));
    const point = report.observation_points[0];
    if (point === undefined) throw new Error("demo point missing");
    point.scope.configured = [{ kind: "network", value: "scope.home" }];
    point.scope.verified = [{ kind: "network", value: "scope.home" }, { kind: "address-family", value: "ipv4" }];
    point.scope.expected_unverified = [{ kind: "network", value: "scope.guest" }];
    render(<CoveragePanel report={report} />);
    const covers = screen.getByRole("group", { name: "What it covers" });
    expect(covers.textContent).not.toContain("Your enrolled network");
    expect(within(covers).getByText("scope.home").closest("li")!.textContent).toContain("Verified now");
    expect(within(covers).getByText("scope.guest").closest("li")!.textContent).toContain("Expected, not verified, found but not configured");
    expect(within(covers).getByText("IPv4").closest("li")!.textContent).toContain("Verified now, found but not configured");
    expect(within(covers).getByRole("list")).toBeTruthy();
  });

  it("renders network-derived text as text rather than executable markup", () => {
    const report = structuredClone(parseCoverageReport(demoCoverageRaw));
    const point = report.observation_points[0];
    const gap = point?.gaps[0];
    if (gap === undefined) throw new Error("demo gap missing");
    gap.summary = '<img src=x onerror="alert(1)">';

    render(<CoveragePanel report={report} />);

    expect(screen.getByText(gap.summary)).toBeTruthy();
    expect(document.querySelector("img")).toBeNull();
  });

  it("keeps accessible headings distinct when point tokens normalize alike", () => {
    const report = structuredClone(parseCoverageReport(demoCoverageRaw));
    const first = report.observation_points[0];
    if (first === undefined) throw new Error("demo point missing");
    first.id = "sensor.one";
    const second = structuredClone(first);
    second.id = "sensor-one";
    report.observation_points.push(second);

    const { container } = render(<CoveragePanel report={report} />);
    const cards = Array.from(container.querySelectorAll("article.observation-card"));
    expect(cards).toHaveLength(2);
    const titleIDs = cards.map((card) => card.getAttribute("aria-labelledby"));
    expect(new Set(titleIDs).size).toBe(2);
    for (const [index, card] of cards.entries()) {
      expect(card.querySelector("h3")?.id).toBe(titleIDs[index]);
    }
  });

  it("opens source recovery guidance when one source needs permission", () => {
    const report = structuredClone(parseCoverageReport(demoCoverageRaw));
    const source = report.observation_points[0]?.sources[1];
    if (source === undefined) throw new Error("demo source missing");
    source.state = "permission-required";
    source.next_step = "Review the local permission for the IPv6 neighbor source.";

    render(<CoveragePanel report={report} />);

    const details = screen.getByText("Technical source status").closest("details");
    expect(details?.open).toBe(true);
    if (details === null) throw new Error("source details missing");
    expect(within(details).getByText(`Next step: ${source.next_step}`)).toBeTruthy();
  });

  it("shows aggregate guidance when multiple observation points disagree", () => {
    const report = structuredClone(parseCoverageReport(demoCoverageRaw));
    const first = report.observation_points[0];
    if (first === undefined) throw new Error("demo point missing");
    const second = structuredClone(first);
    second.id = "device-watch.other-point";
    second.next_step = "Restore the second source.";
    report.observation_points.push(second);
    report.next_step = "Review both observation points before relying on coverage.";

    render(<CoveragePanel report={report} />);

    expect(within(screen.getByLabelText("Overall next step")).getByText(report.next_step)).toBeTruthy();
    expect(screen.getByText(second.next_step)).toBeTruthy();
  });

  it("gives each capability report its own accessible heading", () => {
    const first = parseCoverageReport(demoCoverageRaw);
    const second = { ...first, capability_id: "traffic-watch" };

    const { container } = render(<><CoveragePanel report={first} /><CoveragePanel report={second} /></>);

    const panels = Array.from(container.querySelectorAll("section.coverage-panel"));
    expect(panels).toHaveLength(2);
    const titleIDs = panels.map((panel) => panel.getAttribute("aria-labelledby"));
    expect(new Set(titleIDs).size).toBe(2);
    for (const [index, panel] of panels.entries()) {
      expect(panel.querySelector("h2")?.id).toBe(titleIDs[index]);
    }
  });

  it("does not introduce protection-score language", () => {
    render(<CoveragePanel report={parseCoverageReport(demoCoverageRaw)} />);

    const text = document.body.textContent?.toLowerCase() ?? "";
    expect(text).not.toContain("fully protected");
    expect(text).not.toContain("protection score");
    expect(text).not.toMatch(/\b100%\b/);
  });
});
