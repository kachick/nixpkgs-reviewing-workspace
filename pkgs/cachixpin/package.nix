{
  buildGo127Module,
  makeBinaryWrapper,
  lib,
  cachix,
}:
buildGo127Module {
  pname = "cachixpin";
  version = "0.1.0";

  __structuredAttrs = true;

  src = lib.fileset.toSource {
    root = ../../.;
    fileset = lib.fileset.unions [
      ../../go.mod
      ../../internal/nixexpr
      ../../internal/reviewmeta
      ./.
    ];
  };

  vendorHash = null;

  subPackages = [ "pkgs/cachixpin" ];

  nativeBuildInputs = [
    makeBinaryWrapper
  ];

  postInstall = ''
    wrapProgram "$out/bin/cachixpin" \
      --prefix PATH : ${
        lib.makeBinPath [
          cachix
        ]
      }
  '';

  env.CGO_ENABLED = "0";

  meta = {
    description = "Push and pin built Nix store paths on Cachix";
    mainProgram = "cachixpin";
  };
}
