fn main() {
    println!("cargo:rerun-if-changed=res/agent.rc");
    println!("cargo:rerun-if-changed=res/agent.manifest");
    println!("cargo:rerun-if-changed=res/open-connect.ico");
    println!("cargo:rerun-if-changed=src/platform/mac/shim.m");
    match std::env::var("CARGO_CFG_TARGET_OS").as_deref() {
        Ok("windows") => {
            embed_resource::compile("res/agent.rc", embed_resource::NONE)
                .manifest_required()
                .expect("no se pudo incrustar el manifiesto");
        }
        Ok("macos") => {
            cc::Build::new()
                .file("src/platform/mac/shim.m")
                .flag("-fobjc-arc")
                .flag("-Wall")
                .flag("-Wno-unused-parameter")
                .compile("ocshim");
            for f in [
                "AppKit",
                "ApplicationServices",
                "CoreMedia",
                "CoreVideo",
                "Metal",
                "ScreenCaptureKit",
                "SystemConfiguration",
            ] {
                println!("cargo:rustc-link-lib=framework={f}");
            }
        }
        _ => {}
    }
}
