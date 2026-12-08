use serde::{Deserialize, Serialize};
use url::Url;

use crate::models::item::{ItemCategory, ItemSummary};

/// Known multi-part country-code second-level domains where `eTLD` has 2 labels.
const MULTI_LABEL_PUBLIC_SUFFIXES: &[&str] = &[
    "co.uk", "org.uk", "gov.uk", "ac.uk", "com.cn", "net.cn", "org.cn", "gov.cn", "edu.cn",
    "com.hk", "com.tw", "co.jp", "ne.jp", "or.jp", "com.au", "net.au", "org.au", "com.br",
    "com.sg", "co.kr", "co.in", "co.nz",
];

/// Multi-tenant public hosting suffixes where each subdomain belongs to a DIFFERENT tenant.
/// Example: `alice.github.io` and `bob.github.io` MUST NOT cross-fill credentials!
const MULTI_TENANT_HOSTING_SUFFIXES: &[&str] = &[
    "github.io",
    "gitlab.io",
    "vercel.app",
    "netlify.app",
    "pages.dev",
    "workers.dev",
    "herokuapp.com",
    "appspot.com",
    "azurewebsites.net",
    "cloudfront.net",
];

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
pub enum AutoFillMatchKind {
    ExactOrigin,
    ExactAppIdentifier,
    ExactHost,
    RegistrableDomain,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct AutoFillCandidate {
    pub item: ItemSummary,
    pub score: u32,
    pub match_kind: AutoFillMatchKind,
    pub matched_target: String,
}

/// Computes the phishing-safe registrable domain (`eTLD+1`) for a hostname.
pub fn registrable_domain(host: &str) -> String {
    let lower = host.trim_end_matches('.').to_ascii_lowercase();
    if lower == "localhost" || lower.parse::<std::net::IpAddr>().is_ok() {
        return lower;
    }

    let labels: Vec<&str> = lower.split('.').collect();
    if labels.len() <= 2 {
        return lower;
    }

    let last_two = format!("{}.{}", labels[labels.len() - 2], labels[labels.len() - 1]);
    if MULTI_LABEL_PUBLIC_SUFFIXES.contains(&last_two.as_str())
        || MULTI_TENANT_HOSTING_SUFFIXES.contains(&last_two.as_str())
    {
        if labels.len() >= 3 {
            return format!(
                "{}.{}.{}",
                labels[labels.len() - 3],
                labels[labels.len() - 2],
                labels[labels.len() - 1]
            );
        }
        return lower;
    }

    last_two
}

fn parse_normalized_url(raw: &str) -> Option<Url> {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return None;
    }
    if trimmed.contains("://") {
        Url::parse(trimmed).ok()
    } else {
        Url::parse(&format!("https://{trimmed}")).ok()
    }
}

fn is_local_host(host: &str) -> bool {
    host == "localhost" || host == "127.0.0.1" || host == "::1"
}

/// Finds and ranks AutoFill candidates for a given web URL and/or Apple `app_identifier`
/// (e.g. `com.github.ios`).
pub fn match_autofill_candidates(
    items: &[ItemSummary],
    target_url: Option<&str>,
    target_app_id: Option<&str>,
) -> Vec<AutoFillCandidate> {
    let parsed_target = target_url.and_then(parse_normalized_url);
    let normalized_app = target_app_id
        .map(|s| s.trim().to_ascii_lowercase())
        .filter(|s| !s.is_empty());

    let mut candidates = Vec::new();

    for item in items {
        if item.deleted_at.is_some() || item.overview.category != ItemCategory::Login {
            continue;
        }

        let mut best: Option<(u32, AutoFillMatchKind, String)> = None;

        // 1. Native iOS / macOS App Bundle Identifier match
        if let Some(ref req_app) = normalized_app {
            for stored_app in &item.overview.app_identifiers {
                if stored_app.trim().eq_ignore_ascii_case(req_app) {
                    best = Some((
                        95,
                        AutoFillMatchKind::ExactAppIdentifier,
                        stored_app.clone(),
                    ));
                    break;
                }
            }
        }

        // 2. Web URL Origin / Host / Registrable Domain match
        if let Some(ref req_url) = parsed_target {
            if let Some(req_host) = req_url.host_str() {
                let req_host_lower = req_host.to_ascii_lowercase();
                let req_reg_domain = registrable_domain(&req_host_lower);
                let req_scheme = req_url.scheme();
                let req_port = req_url.port_or_known_default();

                for raw_stored in &item.overview.urls {
                    let Some(stored_url) = parse_normalized_url(raw_stored) else {
                        continue;
                    };
                    let Some(stored_host) = stored_url.host_str() else {
                        continue;
                    };
                    let stored_host_lower = stored_host.to_ascii_lowercase();

                    // Block protocol downgrade phishing (HTTPS credential must never autofill on plain HTTP, except localhost)
                    if stored_url.scheme() == "https"
                        && req_scheme == "http"
                        && !is_local_host(&req_host_lower)
                    {
                        continue;
                    }

                    let candidate_match = if stored_host_lower == req_host_lower
                        && stored_url.scheme() == req_scheme
                        && stored_url.port_or_known_default() == req_port
                    {
                        Some((100, AutoFillMatchKind::ExactOrigin, raw_stored.clone()))
                    } else if stored_host_lower == req_host_lower {
                        Some((90, AutoFillMatchKind::ExactHost, raw_stored.clone()))
                    } else if !is_local_host(&req_host_lower)
                        && registrable_domain(&stored_host_lower) == req_reg_domain
                    {
                        // Guard against matching bare public suffix itself (e.g., "github.io" vs "alice.github.io")
                        if MULTI_TENANT_HOSTING_SUFFIXES.contains(&req_reg_domain.as_str())
                            || MULTI_TENANT_HOSTING_SUFFIXES.contains(&stored_host_lower.as_str())
                        {
                            None
                        } else {
                            Some((75, AutoFillMatchKind::RegistrableDomain, raw_stored.clone()))
                        }
                    } else {
                        None
                    };

                    if let Some((score, kind, target)) = candidate_match {
                        let bonus = if item.overview.favorite { 2 } else { 0 };
                        let total = score + bonus;
                        if best.as_ref().is_none_or(|(b_score, _, _)| total > *b_score) {
                            best = Some((total, kind, target));
                        }
                    }
                }
            }
        }

        if let Some((score, match_kind, matched_target)) = best {
            candidates.push(AutoFillCandidate {
                item: item.clone(),
                score,
                match_kind,
                matched_target,
            });
        }
    }

    candidates.sort_by(|a, b| {
        b.score
            .cmp(&a.score)
            .then_with(|| a.item.overview.title.cmp(&b.item.overview.title))
    });
    candidates
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::models::item::ItemOverview;

    fn make_login(id: &str, title: &str, urls: Vec<&str>, apps: Vec<&str>) -> ItemSummary {
        ItemSummary {
            id: id.to_string(),
            vault_id: "v1".to_string(),
            overview: ItemOverview {
                title: title.to_string(),
                subtitle: "alice@example.com".to_string(),
                category: ItemCategory::Login,
                urls: urls.into_iter().map(String::from).collect(),
                app_identifiers: apps.into_iter().map(String::from).collect(),
                tags: vec![],
                favorite: false,
                has_totp: true,
            },
            revision: 1,
            created_at: 0,
            updated_at: 0,
            deleted_at: None,
        }
    }

    #[test]
    fn test_autofill_anti_phishing_and_subdomain_matching() {
        let items = vec![
            make_login(
                "1",
                "GitHub",
                vec!["https://github.com/login"],
                vec!["com.github.ios"],
            ),
            make_login("2", "Alice Pages", vec!["https://alice.github.io"], vec![]),
            make_login("3", "UK Bank", vec!["https://portal.bank.co.uk"], vec![]),
        ];

        // Subdomain match on github.com -> matches!
        let m1 = match_autofill_candidates(&items, Some("https://gist.github.com"), None);
        assert_eq!(m1.len(), 1);
        assert_eq!(m1[0].item.id, "1");
        assert_eq!(m1[0].match_kind, AutoFillMatchKind::RegistrableDomain);

        // Phishing lookalike domain `evil-github.com` or `github.com.evil.org` -> MUST NOT match!
        assert!(
            match_autofill_candidates(&items, Some("https://evil-github.com"), None).is_empty()
        );
        assert!(
            match_autofill_candidates(&items, Some("https://github.com.evil.org"), None).is_empty()
        );

        // HTTP downgrade attack on HTTPS credential -> MUST NOT match!
        assert!(
            match_autofill_candidates(&items, Some("http://github.com/login"), None).is_empty()
        );

        // Multi-tenant isolation: `bob.github.io` MUST NOT match `alice.github.io`!
        assert!(match_autofill_candidates(&items, Some("https://bob.github.io"), None).is_empty());
        assert_eq!(
            match_autofill_candidates(&items, Some("https://sub.alice.github.io"), None).len(),
            1
        );

        // Multi-part ccTLD `co.uk`: `otherbank.co.uk` MUST NOT match `portal.bank.co.uk`!
        assert!(
            match_autofill_candidates(&items, Some("https://otherbank.co.uk"), None).is_empty()
        );
        assert_eq!(
            match_autofill_candidates(&items, Some("https://auth.bank.co.uk"), None)[0]
                .item
                .id,
            "3"
        );

        // Native iOS/macOS App Bundle ID match
        let app_m = match_autofill_candidates(&items, None, Some("com.github.ios"));
        assert_eq!(app_m.len(), 1);
        assert_eq!(app_m[0].match_kind, AutoFillMatchKind::ExactAppIdentifier);
    }
}
